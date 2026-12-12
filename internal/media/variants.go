package media

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"io"
	"io/fs"
	"os"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/child"
	"github.com/ViktorsBaikers/Boxset/internal/ingest"
	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// ErrArtworkStale reports that a source, clear or recipe fence moved between
// the captured read and the activation of a complete generation.
var ErrArtworkStale = errors.New("media: artwork_stale")

// BatchEncoder is the managed encode seam. The production value is a Runner;
// a proof supplies a deterministic encoder that must still return verified
// outputs.
type BatchEncoder interface {
	Encode(ctx context.Context, source io.Reader, kind Kind, attempt child.AttemptID) (Batch, error)
}

// Publisher owns private artwork publication: source preference, coalesced
// fetch and encode, immutable complete generations and the current pointer.
// Every answer re-checks applicable source rights before bytes or a conditional
// identity is produced.
type Publisher struct {
	db      *store.DB
	root    *os.Root
	urlBase string
	rights  PosterRights
	source  ArtworkSource
	encoder BatchEncoder

	// Now and TemporaryTTL default to the process clock and sixty seconds.
	Now          func() time.Time
	TemporaryTTL time.Duration

	mu      sync.Mutex
	flights map[string]*descriptorFlight

	evidenceMu sync.Mutex
	evidence   map[string]evidenceEntry
}

type evidenceEntry struct {
	generation int64
	digest     string
	ev         DescriptorEvidence
}

func (p *Publisher) storeEvidence(titleID int64, kind Kind, generation int64, digest string, img image.Image) {
	if img == nil {
		return
	}
	ev := EvidenceForImage(img)
	p.evidenceMu.Lock()
	if p.evidence == nil {
		p.evidence = make(map[string]evidenceEntry)
	}
	p.evidence[strconv.FormatInt(titleID, 10)+":"+KindName(kind)] = evidenceEntry{generation: generation, digest: digest, ev: ev}
	p.evidenceMu.Unlock()
}

func (p *Publisher) evidenceFor(titleID int64, kind Kind, generation int64, digest string) (DescriptorEvidence, bool) {
	p.evidenceMu.Lock()
	defer p.evidenceMu.Unlock()
	entry, ok := p.evidence[strconv.FormatInt(titleID, 10)+":"+KindName(kind)]
	if !ok {
		return DescriptorEvidence{}, false
	}
	if generation != 0 && entry.generation == generation {
		return entry.ev, true
	}
	if digest != "" && entry.digest == digest {
		return entry.ev, true
	}
	return DescriptorEvidence{}, false
}

type descriptorFlight struct {
	done chan struct{}
	desc Descriptor
	err  error
}

// NewPublisher opens the owned cache root. A nil rights, source or encoder
// refuses publication instead of serving unowned bytes.
func NewPublisher(db *store.DB, cacheRoot, urlBase string, rights PosterRights, source ArtworkSource, encoder BatchEncoder) (*Publisher, error) {
	if db == nil || cacheRoot == "" {
		return nil, errors.New("media: publisher arguments are incomplete")
	}
	if err := os.MkdirAll(cacheRoot, 0o700); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(cacheRoot)
	if err != nil {
		return nil, err
	}
	return &Publisher{
		db: db, root: root, urlBase: strings.TrimSuffix(urlBase, "/"),
		rights: rights, source: source, encoder: encoder,
		Now: time.Now, TemporaryTTL: time.Minute,
		flights: make(map[string]*descriptorFlight),
	}, nil
}

// Close releases the owned cache root.
func (p *Publisher) Close() error { return p.root.Close() }

// Image is one served artwork representation.
type Image struct {
	Bytes        []byte
	ETag         string
	ContentType  string
	CacheControl string
}

// Descriptor returns the current publication of a title and kind. A miss is
// coalesced: one fetch and one encode serve every waiting caller.
func (p *Publisher) Descriptor(ctx context.Context, titleID int64, kind Kind) (Descriptor, error) {
	if titleID < 1 || !kind.valid() {
		return Descriptor{}, &ArtworkError{Reason: ReasonArtworkNotFound}
	}
	key := strconv.FormatInt(titleID, 10) + ":" + KindName(kind)
	p.mu.Lock()
	if flight, ok := p.flights[key]; ok {
		p.mu.Unlock()
		<-flight.done
		return flight.desc, flight.err
	}
	flight := &descriptorFlight{done: make(chan struct{})}
	p.flights[key] = flight
	p.mu.Unlock()

	desc, err := p.obtain(ctx, titleID, kind)

	p.mu.Lock()
	flight.desc, flight.err = desc, err
	delete(p.flights, key)
	close(flight.done)
	p.mu.Unlock()
	return desc, err
}

// observe applies the rights read that precedes every descriptor, byte and
// conditional answer.
func (p *Publisher) observe(ctx context.Context, titleID int64) (PosterObservation, error) {
	if p.rights == nil {
		return PosterObservation{}, &ArtworkError{Reason: ReasonArtworkRights}
	}
	observation, err := p.rights.ObservePoster(ctx, titleID)
	if err != nil {
		return PosterObservation{}, err
	}
	if !observation.Eligible {
		reason := observation.Reason
		if reason == "" {
			reason = "rights_unavailable"
		}
		return PosterObservation{}, &ArtworkError{Reason: ReasonArtworkRights, Params: map[string]string{"reason": reason}}
	}
	return observation, nil
}

// obtain reads the stored source state, serves a matching complete generation,
// or publishes one new complete generation.
func (p *Publisher) obtain(ctx context.Context, titleID int64, kind Kind) (Descriptor, error) {
	if _, err := p.observe(ctx, titleID); err != nil {
		return Descriptor{}, err
	}
	facts, err := p.readSourceFacts(ctx, titleID)
	if err != nil {
		return Descriptor{}, err
	}
	candidate, haveSource := sourceCandidate(kind, facts)
	current, haveCurrent, err := p.readCurrent(ctx, titleID, kind)
	if err != nil {
		return Descriptor{}, err
	}
	if !haveSource {
		if haveCurrent {
			// The provider no longer states a usable representation. The stored
			// generation is not proof of current source rights, so it is withheld.
			return Descriptor{TitleID: titleID, Kind: kind, Revision: current.Revision,
				ClearEpoch: facts.ClearEpoch, State: StatePending, Variants: nil}, nil
		}
		return Descriptor{TitleID: titleID, Kind: kind, Revision: max(1, facts.TitleRevision),
			ClearEpoch: facts.ClearEpoch, State: StatePending, Variants: nil}, nil
	}
	usable, err := p.verifyRepresentative(current, kind)
	if err != nil {
		return Descriptor{}, err
	}
	if haveCurrent && currentMatches(current, candidate, facts.ClearEpoch) && usable {
		return p.currentDescriptor(current, titleID, kind), nil
	}
	source := &DescriptorSource{Provider: candidate.Provider, ProviderID: candidate.ID,
		SourceRevision: candidate.Revision, AttributionText: attributionText(candidate.Provider),
		AttributionLinkID: candidate.Provider}
	// A live provider JPEG from the same source fence and short window is reused
	// instead of re-fetching and re-encoding on every view.
	if temporary, ok, readErr := p.readTemporary(ctx, titleID, kind, p.now().Unix()); readErr == nil && ok &&
		temporaryMatches(temporary, candidate, facts.ClearEpoch) {
		if _, fileErr := p.readOwnedFile(temporary.RelativePath, temporary.ContentSHA256); fileErr == nil {
			return p.temporaryDescriptor(temporary, facts.ClearEpoch, source), nil
		}
	}
	desc, err := p.publish(ctx, titleID, kind, facts, candidate)
	if err == nil {
		return desc, nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return Descriptor{}, err
	}
	if usable, verifyErr := p.verify(current); verifyErr != nil {
		return Descriptor{}, verifyErr
	} else if haveCurrent && usable && current.ClearEpoch == facts.ClearEpoch {
		// A failed replacement preserves the prior usable generation only while
		// its clear fence is still the current one.
		return p.currentDescriptor(current, titleID, kind), nil
	}
	if temporary, ok, readErr := p.readTemporary(ctx, titleID, kind, p.now().Unix()); readErr == nil && ok {
		return p.temporaryDescriptor(temporary, facts.ClearEpoch, source), nil
	}
	return Descriptor{}, err
}

// publish fetches one admitted source representation, encodes it, and activates
// the complete generation. A genuine encode failure publishes the provider JPEG
// under its separate short-lived identity; it never becomes a final variant.
func (p *Publisher) publish(ctx context.Context, titleID int64, kind Kind, facts sourceFacts, candidate SourceCandidate) (Descriptor, error) {
	if p.source == nil || p.encoder == nil {
		return Descriptor{}, &ArtworkError{Reason: ReasonArtworkNotFound, Params: map[string]string{"reason": "artwork_pending"}}
	}
	data, err := p.source.Artwork(ctx, kind, candidate)
	if err != nil {
		return Descriptor{}, err
	}
	if len(data) == 0 || len(data) > MaxVariantBytes {
		return Descriptor{}, &ArtworkError{Reason: ReasonArtworkCorrupt, Params: map[string]string{"stage": "source"}}
	}
	attempt, err := NewAttemptID()
	if err != nil {
		return Descriptor{}, err
	}
	batch, encodeErr := p.encoder.Encode(ctx, bytes.NewReader(data), kind, attempt)
	if encodeErr == nil {
		desc, err := p.activateBatch(ctx, titleID, kind, facts, candidate, data, batch, attempt)
		if err == nil {
			return desc, nil
		}
		if errors.Is(err, ErrArtworkStale) {
			return Descriptor{}, err
		}
		return Descriptor{}, err
	}
	if err := ValidatePoster(data, MaxPosterBytes); err != nil {
		return Descriptor{}, err
	}
	decoded, _, err := ingest.Image(bytes.NewReader(data))
	if err != nil {
		return Descriptor{}, err
	}
	bounds := decoded.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width < 1 || height < 1 || width > ingest.MaxImageSide || height > ingest.MaxImageSide {
		return Descriptor{}, &ArtworkError{Reason: ReasonArtworkCorrupt, Params: map[string]string{"stage": "temporary_bounds"}}
	}
	sum := sha256.Sum256(data)
	digest := hex.EncodeToString(sum[:])
	p.storeEvidence(titleID, kind, 0, digest, decoded)
	relative := path.Join("temporary", strconv.FormatInt(titleID, 10), KindName(kind), digest+".jpg")
	if err := p.writeImmutable(relative, data, digest); err != nil {
		return Descriptor{}, err
	}
	now := p.now().Unix()
	row := temporaryRow{
		TitleID: titleID, Kind: kind, ContentSHA256: digest,
		Source: DescriptorSource{Provider: candidate.Provider, ProviderID: candidate.ID,
			SourceRevision: candidate.Revision, AttributionText: attributionText(candidate.Provider),
			AttributionLinkID: candidate.Provider},
		SourcePath: candidate.Path, ClearEpoch: facts.ClearEpoch,
		Width: uint32(width), Height: uint32(height),
		RelativePath: relative, ByteSize: int64(len(data)),
		ExpiresAt: now + int64(p.temporaryTTL()/time.Second),
	}
	expired, err := p.saveTemporary(ctx, row)
	if err != nil {
		return Descriptor{}, err
	}
	for _, stale := range expired {
		_ = p.root.Remove(stale)
	}
	temp, ok, err := p.readTemporary(ctx, titleID, kind, now)
	if err != nil {
		return Descriptor{}, err
	}
	if !ok {
		return Descriptor{}, &ArtworkError{Reason: ReasonArtworkNotFound}
	}
	source := &DescriptorSource{Provider: candidate.Provider, ProviderID: candidate.ID,
		SourceRevision: candidate.Revision, AttributionText: attributionText(candidate.Provider),
		AttributionLinkID: candidate.Provider}
	return p.temporaryDescriptor(temp, facts.ClearEpoch, source), nil
}

func (p *Publisher) temporaryTTL() time.Duration {
	if p.TemporaryTTL > 0 {
		return p.TemporaryTTL
	}
	return time.Minute
}

func (p *Publisher) activateBatch(ctx context.Context, titleID int64, kind Kind, facts sourceFacts, candidate SourceCandidate, data []byte, batch Batch, attempt child.AttemptID) (Descriptor, error) {
	if batch.Kind != kind {
		return Descriptor{}, &ArtworkError{Reason: ReasonArtworkCorrupt, Params: map[string]string{"stage": "batch_kind"}}
	}
	if batch.AttemptID != attempt {
		return Descriptor{}, &ArtworkError{Reason: ReasonArtworkCorrupt, Params: map[string]string{"stage": "batch_attempt"}}
	}
	sourceSum := sha256.Sum256(data)
	if batch.SourceSHA256 != sourceSum {
		return Descriptor{}, &ArtworkError{Reason: ReasonArtworkCorrupt, Params: map[string]string{"stage": "source_digest"}}
	}
	widths := kind.widths()
	if len(batch.Variants) != len(widths) || len(batch.Variants) == 0 {
		return Descriptor{}, &ArtworkError{Reason: ReasonArtworkCorrupt, Params: map[string]string{"stage": "variant_count"}}
	}
	generation, err := p.nextGeneration(ctx, titleID, kind, facts.ClearEpoch)
	if err != nil {
		return Descriptor{}, err
	}
	dir := path.Join("generations", strconv.FormatInt(titleID, 10), KindName(kind), hex.EncodeToString(sourceSum[:]))
	variants := make([]variantRow, 0, len(batch.Variants))
	for ordinal, variant := range batch.Variants {
		if variant.Width != widths[ordinal] || variant.Height < 1 || variant.Height > ingest.MaxImageSide ||
			(variant.Codec != CodecAVIF && variant.Codec != CodecJPEG) || len(variant.Bytes) == 0 ||
			len(variant.Bytes) > MaxVariantBytes {
			return Descriptor{}, &ArtworkError{Reason: ReasonArtworkCorrupt, Params: map[string]string{"stage": "variant_shape"}}
		}
		sum := sha256.Sum256(variant.Bytes)
		if variant.SHA256 != sum {
			return Descriptor{}, &ArtworkError{Reason: ReasonArtworkCorrupt, Params: map[string]string{"stage": "variant_digest"}}
		}
		contentDigest := hex.EncodeToString(sum[:])
		name := strconv.FormatUint(uint64(variant.Width), 10) + "-" + contentDigest +
			"-r" + strconv.FormatUint(uint64(RecipeVersion), 10) + variant.Codec.extension()
		relative := path.Join(dir, name)
		if err := p.writeImmutable(relative, variant.Bytes, hex.EncodeToString(sum[:])); err != nil {
			return Descriptor{}, err
		}
		variants = append(variants, variantRow{
			Ordinal: ordinal, Width: variant.Width, Height: variant.Height, Codec: variant.Codec,
			RecipeVersion: RecipeVersion, ContentSHA256: contentDigest,
			RelativePath: relative, ByteSize: int64(len(variant.Bytes)),
		})
	}
	record := publicationRecord{
		TitleID: titleID, Kind: kind, Generation: generation,
		Source: DescriptorSource{Provider: candidate.Provider, ProviderID: candidate.ID,
			SourceRevision: candidate.Revision, AttributionText: attributionText(candidate.Provider),
			AttributionLinkID: candidate.Provider},
		SourcePath: candidate.Path, SourceSHA256: hex.EncodeToString(sourceSum[:]),
		SourceWidth: candidate.Width, RecipeVersion: RecipeVersion,
		ClearEpoch: facts.ClearEpoch, Variants: variants,
	}
	_, revision, err := p.activate(ctx, record, facts)
	if err != nil {
		return Descriptor{}, err
	}
	current, ok, err := p.readCurrent(ctx, titleID, kind)
	if err != nil {
		return Descriptor{}, err
	}
	if !ok || current.Generation != generation {
		return Descriptor{}, &ArtworkError{Reason: ReasonArtworkStale}
	}
	current.Revision = revision
	if img, _, derr := ingest.Image(bytes.NewReader(data)); derr == nil {
		p.storeEvidence(titleID, kind, generation, "", img)
	}
	return p.currentDescriptor(current, titleID, kind), nil
}

// writeImmutable creates one final file and proves an existing identical name
// already holds the same bytes. It never replaces content.
func (p *Publisher) writeImmutable(relative string, data []byte, digest string) error {
	err := p.writeOwnedFile(relative, data)
	if err == nil {
		return nil
	}
	if !errors.Is(err, fs.ErrExist) {
		return err
	}
	if _, err := p.readOwnedFile(relative, digest); err == nil {
		return nil
	}
	// The owned file no longer matches its immutable identity. It is
	// rebuildable, so the corrupted name is replaced with the verified bytes.
	if err := p.root.Remove(relative); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return p.writeOwnedFile(relative, data)
}

// verify proves every current variant file is present and unchanged. A missing
// or changed owned file is republishable; any other read failure is transient
// and is returned instead of triggering a refetch.
func (p *Publisher) verify(current generationRow) (bool, error) {
	if len(current.Variants) == 0 {
		return false, nil
	}
	for _, variant := range current.Variants {
		if _, err := p.readOwnedFile(variant.RelativePath, variant.ContentSHA256); err != nil {
			var refusal *ArtworkError
			if errors.As(err, &refusal) {
				return false, nil
			}
			return false, err
		}
	}
	return true, nil
}

// verifyRepresentative is the descriptor hot-path proof: index rows must
// be complete for the kind and the representative (first) variant file
// must hash-verify. Other variants are hash-verified on their own Serve;
// the publish-failure fallback keeps the full verify above.
func (p *Publisher) verifyRepresentative(current generationRow, kind Kind) (bool, error) {
	widths := kind.widths()
	if len(current.Variants) != len(widths) || len(widths) == 0 {
		return false, nil
	}
	for i, variant := range current.Variants {
		if variant.Ordinal != i || variant.Width != widths[i] || variant.Height < 1 ||
			variant.ContentSHA256 == "" || variant.RelativePath == "" || variant.ByteSize < 1 {
			return false, nil
		}
	}
	first := current.Variants[0]
	if _, err := p.readOwnedFile(first.RelativePath, first.ContentSHA256); err != nil {
		var refusal *ArtworkError
		if errors.As(err, &refusal) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// currentMatches reports whether the stored generation still names the current
// source representation and clear fence.
func temporaryMatches(temporary temporaryRow, candidate SourceCandidate, clearEpoch int64) bool {
	return temporary.Source.Provider == candidate.Provider && temporary.Source.ProviderID == candidate.ID &&
		temporary.Source.SourceRevision == candidate.Revision && temporary.SourcePath == candidate.Path &&
		temporary.ClearEpoch == clearEpoch
}

func currentMatches(current generationRow, candidate SourceCandidate, clearEpoch int64) bool {
	return current.Source.Provider == candidate.Provider &&
		current.Source.ProviderID == candidate.ID &&
		current.Source.SourceRevision == candidate.Revision &&
		current.SourcePath == candidate.Path &&
		current.SourceWidth == candidate.Width &&
		current.RecipeVersion == RecipeVersion &&
		current.ClearEpoch == clearEpoch
}

func sourceCandidate(kind Kind, facts sourceFacts) (SourceCandidate, bool) {
	provider, id, ok := strings.Cut(facts.MetadataID, ":")
	if !ok || id == "" || provider != "tmdb" {
		return SourceCandidate{}, false
	}
	var storedPath string
	switch kind {
	case KindPoster:
		storedPath = facts.PosterPath
	case KindBackdrop:
		// Admitted only from its own stored backdrop fact — never derived
		// from the poster path. Empty stays pending.
		storedPath = facts.BackdropPath
	default:
		// Still/profile/logo have no stored facts or admitted tiers in
		// this owner; TVDB/AniList producers likewise remain unbuilt.
		return SourceCandidate{}, false
	}
	if storedPath == "" {
		return SourceCandidate{}, false
	}
	return chooseSource(kind, []SourceCandidate{{
		Provider: provider, ID: id, Revision: facts.SourceRevision,
		Path: storedPath, Width: sourceWidth(kind),
	}})
}

func (p *Publisher) currentDescriptor(current generationRow, titleID int64, kind Kind) Descriptor {
	desc := Descriptor{
		TitleID: titleID, Kind: kind, Revision: max(1, current.Revision),
		ClearEpoch: current.ClearEpoch, State: StateFinal,
		Source: &DescriptorSource{Provider: current.Source.Provider, ProviderID: current.Source.ProviderID,
			SourceRevision: current.Source.SourceRevision, AttributionText: attributionText(current.Source.Provider),
			AttributionLinkID: current.Source.Provider},
		Variants: make([]DescriptorVariant, 0, len(current.Variants)),
	}
	for _, variant := range current.Variants {
		desc.Variants = append(desc.Variants, DescriptorVariant{
			Width: variant.Width, Height: variant.Height, Codec: variant.Codec,
			RecipeVersion: variant.RecipeVersion, ContentSHA256: variant.ContentSHA256,
			URL: p.variantURL(titleID, kind, publishedVariantName(current.ClearEpoch, variant.ContentSHA256, variant.Width, variant.Codec)),
		})
	}
	if ev, ok := p.evidenceFor(titleID, kind, current.Generation, ""); ok {
		desc.ThumbHash, desc.Fill, desc.Ink = ev.ThumbHash, ev.Fill, ev.Ink
	}
	return desc
}

func (p *Publisher) temporaryDescriptor(row temporaryRow, clearEpoch int64, source *DescriptorSource) Descriptor {
	name := "temp-" + row.ContentSHA256 + ".jpg"
	desc := Descriptor{
		TitleID: row.TitleID, Kind: row.Kind, Revision: max(1, row.Revision),
		ClearEpoch: max(1, clearEpoch), State: StateTemporary, Source: source,
		Variants: []DescriptorVariant{{
			Width: row.Width, Height: row.Height, Codec: CodecJPEG,
			RecipeVersion: RecipeVersion, ContentSHA256: row.ContentSHA256,
			URL: p.variantURL(row.TitleID, row.Kind, name),
		}},
	}
	if ev, ok := p.evidenceFor(row.TitleID, row.Kind, 0, row.ContentSHA256); ok {
		desc.ThumbHash, desc.Fill, desc.Ink = ev.ThumbHash, ev.Fill, ev.Ink
	}
	return desc
}

func (p *Publisher) variantURL(titleID int64, kind Kind, name string) string {
	return p.urlBase + "/api/v1/artwork/" + strconv.FormatInt(titleID, 10) + "/" + KindName(kind) + "/" + name
}

func attributionText(provider string) string {
	switch provider {
	case "tmdb":
		return "The Movie Database (TMDB)"
	case "tvdb":
		return "TheTVDB"
	case "anilist":
		return "AniList"
	default:
		return ""
	}
}

// Serve returns one representation by its immutable URL segment. Rights are
// observed before any byte or conditional identity is produced.
func (p *Publisher) Serve(ctx context.Context, titleID int64, kind Kind, name string) (Image, error) {
	if titleID < 1 || !kind.valid() {
		return Image{}, &ArtworkError{Reason: ReasonArtworkNotFound}
	}
	if _, err := p.observe(ctx, titleID); err != nil {
		return Image{}, err
	}
	now := p.now().Unix()
	if strings.HasPrefix(name, "temp-") && strings.HasSuffix(name, ".jpg") {
		digest := strings.TrimSuffix(strings.TrimPrefix(name, "temp-"), ".jpg")
		if len(digest) != 64 || strings.Trim(digest, "0123456789abcdef") != "" {
			return Image{}, &ArtworkError{Reason: ReasonArtworkNotFound}
		}
		row, err := p.readTemporaryByName(ctx, titleID, kind, digest)
		if err != nil {
			return Image{}, err
		}
		if row.ExpiresAt <= now {
			return Image{}, &ArtworkError{Reason: ReasonArtworkNotFound, Params: map[string]string{"reason": "temporary_expired"}}
		}
		epoch, err := p.currentClearEpoch(ctx)
		if err != nil {
			return Image{}, err
		}
		if row.ClearEpoch != epoch {
			return Image{}, &ArtworkError{Reason: ReasonArtworkStale, Params: map[string]string{"reason": "clear_epoch"}}
		}
		data, err := p.readOwnedFile(row.RelativePath, row.ContentSHA256)
		if err != nil {
			return Image{}, err
		}
		maxAge := max(1, row.ExpiresAt-now)
		return Image{Bytes: data, ETag: `"` + row.ContentSHA256 + `"`, ContentType: "image/jpeg",
			CacheControl: "private, max-age=" + strconv.FormatInt(maxAge, 10) + ", must-revalidate"}, nil
	}
	epoch, err := p.currentClearEpoch(ctx)
	if err != nil {
		return Image{}, err
	}
	urlEpoch, digest, width, codec, ok := parsePublishedVariantName(name)
	if !ok || urlEpoch != epoch {
		return Image{}, &ArtworkError{Reason: ReasonArtworkStale, Params: map[string]string{"reason": "clear_epoch"}}
	}
	record, variant, err := p.readVariant(ctx, titleID, kind, digest, width, codec)
	if err != nil {
		return Image{}, err
	}
	if record.ClearEpoch != epoch {
		return Image{}, &ArtworkError{Reason: ReasonArtworkStale, Params: map[string]string{"reason": "clear_epoch"}}
	}
	data, err := p.readOwnedFile(variant.RelativePath, variant.ContentSHA256)
	if err != nil {
		return Image{}, err
	}
	return Image{Bytes: data, ETag: `"` + variant.ContentSHA256 + `"`,
		ContentType: imageContentType(codec), CacheControl: "private, max-age=31536000, immutable"}, nil
}

func imageContentType(codec Codec) string {
	if codec == CodecJPEG {
		return "image/jpeg"
	}
	return "image/avif"
}

func (p *Publisher) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}
