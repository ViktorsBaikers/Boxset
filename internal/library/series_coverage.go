package library

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Verified per-slot episode coverage. A coverage link is accepted only from a
// committed publication receipt: the receipt must be verified, its committed
// library linkage must name the same file, and the file, episode, required
// part and slot must all belong to the same title under the current mapping.
// A caller flag, a file row alone, or a partial set of parts never counts as
// availability; availability requires every known required part covered.

var (
	// ErrCoverageConflict: the same episode/part/slot already resolves to a
	// different file, receipt or member, or the supplied mapping is stale.
	ErrCoverageConflict = errors.New("library: coverage conflict")
	// ErrCoverageReceipt: the supplied publication receipt does not attest
	// this exact file/member relationship.
	ErrCoverageReceipt = errors.New("library: coverage receipt refused")
)

// CoverageLink is one verified required-part link of one episode at one slot.
type CoverageLink struct {
	TitleID               int64
	SlotID                int64
	EpisodeID             int64
	PartID                int64
	FileID                int64
	SelectionID           int64
	SelectionRevision     int64
	SelectedFileID        int64
	PublicationReceiptRef string
	SelectionMemberRef    string
	MappingRevision       int64
	Revision              int64
}

func (l CoverageLink) validate() error {
	for name, v := range map[string]int64{
		"title": l.TitleID, "slot": l.SlotID, "episode": l.EpisodeID,
		"part": l.PartID, "file": l.FileID, "mapping revision": l.MappingRevision,
	} {
		if v < 1 {
			return invalid(name, "must be positive")
		}
	}
	if len(l.PublicationReceiptRef) < 1 || len(l.PublicationReceiptRef) > 128 {
		return invalid("publication receipt", "must be 1-128 bytes")
	}
	if l.SelectionID < 1 || l.SelectionRevision < 1 || l.SelectedFileID < 1 {
		return invalid("selection member", "typed selection id, revision and selected file are required")
	}
	if l.SelectedFileID != l.FileID {
		return invalid("selected file", "must be the linked file")
	}
	if len(l.SelectionMemberRef) > 128 {
		return invalid("selection member", "must be at most 128 bytes")
	}
	return nil
}

// CommitCoverageLink commits one verified coverage link in the caller's
// transaction and resyncs that episode's Wanted projection row. Replaying
// the identical link is a no-op: it writes nothing and moves no revision.
func CommitCoverageLink(ctx context.Context, tx *sql.Tx, link CoverageLink) error {
	_, err := commitCoverageLinks(ctx, tx, []CoverageLink{link}, time.Now().Unix())
	return err
}

// CommitCoverageLinks commits a pack batch in the caller's transaction: every
// link is verified first, identical duplicates collapse, a conflicting
// duplicate refuses the batch, and each affected slot's coverage revision
// moves at most once.
func CommitCoverageLinks(ctx context.Context, tx *sql.Tx, links []CoverageLink) error {
	_, err := commitCoverageLinks(ctx, tx, links, time.Now().Unix())
	return err
}

func commitCoverageLinks(ctx context.Context, tx *sql.Tx, links []CoverageLink, evaluatedAt int64) (map[int64]bool, error) {
	if len(links) == 0 {
		return nil, invalid("coverage links", "must not be empty")
	}
	if len(links) > 5000 {
		return nil, invalid("coverage links", "must be at most 5000")
	}
	seen := make(map[[3]int64]CoverageLink, len(links))
	unique := make([]CoverageLink, 0, len(links))
	// Validate the whole batch before any write so a refusal leaves the
	// caller's transaction untouched by this function.
	for _, link := range links {
		if err := link.validate(); err != nil {
			return nil, err
		}
		key := [3]int64{link.EpisodeID, link.PartID, link.SlotID}
		if prev, ok := seen[key]; ok {
			if prev != link {
				return nil, fmt.Errorf("%w: batch duplicate for episode %d part %d slot %d", ErrCoverageConflict, link.EpisodeID, link.PartID, link.SlotID)
			}
			continue
		}
		seen[key] = link
		unique = append(unique, link)
	}
	mappings := make(map[int64]int64)
	for _, link := range unique {
		if err := verifyCoverageLink(ctx, tx, link, mappings); err != nil {
			return nil, err
		}
	}
	changedSlots := map[int64]bool{}
	for _, link := range unique {
		changed, err := insertCoverageLink(ctx, tx, link)
		if err != nil {
			return nil, err
		}
		if !changed {
			continue
		}
		rowChanged, err := syncSeriesWantedRow(ctx, tx, link.TitleID, link.SlotID, link.EpisodeID, evaluatedAt, "UTC")
		if err != nil {
			return nil, err
		}
		if rowChanged {
			changedSlots[link.SlotID] = true
		}
	}
	for slotID := range changedSlots {
		var titleID int64
		for _, link := range unique {
			if link.SlotID == slotID {
				titleID = link.TitleID
				break
			}
		}
		if _, err := tx.ExecContext(ctx, `UPDATE title_rollup SET revision = revision + 1 WHERE title_id = ? AND slot_id = ?`, titleID, slotID); err != nil {
			return nil, err
		}
	}
	return changedSlots, nil
}

// verifyCoverageLink checks the member relationship and the committed
// receipt linkage. The receipt reference may name the verified receipt by
// its canonical decimal ID or by the evidence digest the committed linkage
// retained; either form must resolve to a verified receipt whose committed
// library linkage names this exact file.
func verifyCoverageLink(ctx context.Context, tx *sql.Tx, link CoverageLink, mappings map[int64]int64) error {
	var episodeTitle int64
	err := tx.QueryRowContext(ctx, `SELECT title_id FROM episode WHERE id = ?`, link.EpisodeID).Scan(&episodeTitle)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: episode %d", ErrNotFound, link.EpisodeID)
	}
	if err != nil {
		return err
	}
	if episodeTitle != link.TitleID {
		return fmt.Errorf("%w: episode %d belongs to title %d", ErrCoverageConflict, link.EpisodeID, episodeTitle)
	}
	var partEpisode int64
	err = tx.QueryRowContext(ctx, `SELECT episode_id FROM episode_required_part WHERE id = ? AND title_id = ?`, link.PartID, link.TitleID).Scan(&partEpisode)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: required part %d", ErrNotFound, link.PartID)
	}
	if err != nil {
		return err
	}
	if partEpisode != link.EpisodeID {
		return fmt.Errorf("%w: part %d belongs to episode %d", ErrCoverageConflict, link.PartID, partEpisode)
	}
	var slotTitle int64
	err = tx.QueryRowContext(ctx, `SELECT title_id FROM slot WHERE id = ?`, link.SlotID).Scan(&slotTitle)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: slot %d", ErrNotFound, link.SlotID)
	}
	if err != nil {
		return err
	}
	if slotTitle != link.TitleID {
		return fmt.Errorf("%w: slot %d belongs to title %d", ErrCoverageConflict, link.SlotID, slotTitle)
	}
	mapping, ok := mappings[link.TitleID]
	if !ok {
		var err error
		mapping, err = scopeMappingRevision(ctx, tx, link.TitleID)
		if err != nil {
			return err
		}
		mappings[link.TitleID] = mapping
	}
	if link.MappingRevision != mapping {
		return fmt.Errorf("%w: mapping revision %d, want %d", ErrCoverageConflict, link.MappingRevision, mapping)
	}
	var fileSlot int64
	err = tx.QueryRowContext(ctx, `SELECT slot_id FROM file WHERE id = ?`, link.FileID).Scan(&fileSlot)
	if errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("%w: file %d", ErrNotFound, link.FileID)
	}
	if err != nil {
		return err
	}
	if fileSlot != link.SlotID {
		return fmt.Errorf("%w: file %d belongs to slot %d", ErrCoverageConflict, link.FileID, fileSlot)
	}
	if !coverageReceiptAttested(ctx, tx, link) {
		return fmt.Errorf("%w: receipt reference does not attest file %d", ErrCoverageReceipt, link.FileID)
	}
	return nil
}

// coverageReceiptAttested reports whether a verified publication receipt and
// its committed library linkage attest this file and this exact typed
// selection member. A receipt ID alone, a caller assertion, a NULL-selection
// linkage, or file existence never attests.
func coverageReceiptAttested(ctx context.Context, tx *sql.Tx, link CoverageLink) bool {
	ref := link.PublicationReceiptRef
	var ok int64
	err := tx.QueryRowContext(ctx, `
		SELECT count(*) FROM library_publication_link l
		JOIN fileplace_publication_receipt r ON r.id = l.receipt_id AND r.state = 'verified'
		WHERE l.file_id = ? AND l.selection_id = ? AND l.selection_revision = ? AND l.selected_file_id = ?
		  AND (CAST(l.receipt_id AS TEXT) = ? OR l.evidence_sha256 = ?)`,
		link.FileID, link.SelectionID, link.SelectionRevision, link.SelectedFileID, ref, ref).Scan(&ok)
	return err == nil && ok > 0
}

// memberRefOf renders the stored selection member reference from the typed
// triple, so stored links carry their attested member identity.
func memberRefOf(link CoverageLink) string {
	return fmt.Sprintf("%d:%d:%d", link.SelectionID, link.SelectionRevision, link.SelectedFileID)
}

// attestedLinkSQL is the attested-link EXISTS predicate over episode_file_part
// alias p: the stored member reference parses back to the typed triple, which
// must match a verified receipt's committed linkage on this file. A stored
// reference that does not parse to the linkage triple never attests.
const attestedLinkSQL = `EXISTS (
		SELECT 1 FROM library_publication_link l
		JOIN fileplace_publication_receipt r ON r.id = l.receipt_id AND r.state = 'verified'
		WHERE l.file_id = p.file_id AND l.selected_file_id = p.file_id
		  AND l.selection_id = CAST(substr(p.selection_member_ref, 1, instr(p.selection_member_ref, ':') - 1) AS INTEGER)
		  AND l.selection_revision = CAST(substr(substr(p.selection_member_ref, instr(p.selection_member_ref, ':') + 1), 1, instr(substr(p.selection_member_ref, instr(p.selection_member_ref, ':') + 1), ':') - 1) AS INTEGER)
		  AND CAST(substr(substr(p.selection_member_ref, instr(p.selection_member_ref, ':') + 1), instr(substr(p.selection_member_ref, instr(p.selection_member_ref, ':') + 1), ':') + 1) AS INTEGER) = p.file_id
		  AND (CAST(l.receipt_id AS TEXT) = p.publication_receipt_ref OR l.evidence_sha256 = p.publication_receipt_ref))`

func insertCoverageLink(ctx context.Context, tx *sql.Tx, link CoverageLink) (bool, error) {
	var fileID, mapping int64
	var receiptRef, memberRef string
	err := tx.QueryRowContext(ctx, `
		SELECT file_id, publication_receipt_ref, selection_member_ref, mapping_revision
		FROM episode_file_part WHERE episode_id = ? AND required_part_id = ? AND slot_id = ?`,
		link.EpisodeID, link.PartID, link.SlotID).Scan(&fileID, &receiptRef, &memberRef, &mapping)
	switch {
	case err == nil:
		if fileID == link.FileID && receiptRef == link.PublicationReceiptRef &&
			memberRef == memberRefOf(link) && mapping == link.MappingRevision {
			return false, nil
		}
		return false, fmt.Errorf("%w: episode %d part %d slot %d already linked to file %d", ErrCoverageConflict, link.EpisodeID, link.PartID, link.SlotID, fileID)
	case errors.Is(err, sql.ErrNoRows):
	default:
		return false, err
	}
	revision := link.Revision
	if revision < 1 {
		revision = 1
	}
	_, err = tx.ExecContext(ctx, `
		INSERT INTO episode_file_part
			(episode_id, title_id, required_part_id, slot_id, file_id, publication_receipt_ref, selection_member_ref, mapping_revision, revision)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		link.EpisodeID, link.TitleID, link.PartID, link.SlotID, link.FileID,
		link.PublicationReceiptRef, memberRefOf(link), link.MappingRevision, revision)
	return err == nil, err
}

// coverageParts returns the verified required-part links of one episode at
// one slot under the current mapping.
func coverageParts(ctx context.Context, tx *sql.Tx, titleID, slotID, episodeID, mapping int64) (covered, total int64, err error) {
	if err = tx.QueryRowContext(ctx, `
		SELECT count(*) FROM episode_file_part p
		JOIN file f ON f.id = p.file_id AND f.slot_id = p.slot_id
		WHERE p.title_id = ? AND p.slot_id = ? AND p.episode_id = ? AND p.mapping_revision = ?
		  AND `+attestedLinkSQL,
		titleID, slotID, episodeID, mapping).Scan(&covered); err != nil {
		return 0, 0, err
	}
	err = tx.QueryRowContext(ctx, `SELECT count(*) FROM episode_required_part WHERE title_id = ? AND episode_id = ?`,
		titleID, episodeID).Scan(&total)
	return covered, total, err
}
