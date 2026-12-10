package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/media"
)

// ArtworkService is the private publication capability behind the descriptor
// operation. A composition without it answers recovering, never a fabricated
// descriptor.
type ArtworkService interface {
	ArtworkDescriptor(ctx context.Context, titleID int64, kind media.Kind) (media.Descriptor, error)
}

// ArtworkSource is the admitted provider identity behind one publication.
type ArtworkSource struct {
	Provider          string `json:"provider" enum:"tmdb,tvdb,anilist"`
	ProviderID        string `json:"providerId" minLength:"1" maxLength:"256"`
	SourceRevision    string `json:"sourceRevision" maxLength:"128"`
	AttributionText   string `json:"attributionText" maxLength:"4096"`
	AttributionLinkID string `json:"attributionLinkId" maxLength:"128"`
}

// ArtworkVariant is one verified published output.
type ArtworkVariant struct {
	Width         uint32 `json:"width" minimum:"1" maximum:"8192"`
	Height        uint32 `json:"height" minimum:"1" maximum:"8192"`
	Codec         string `json:"codec" enum:"avif,jpeg"`
	RecipeVersion uint32 `json:"recipeVersion" minimum:"1"`
	ContentSHA256 string `json:"contentSha256" pattern:"^[0-9a-f]{64}$"`
	URL           string `json:"url" minLength:"1" maxLength:"2048"`
}

// ArtworkDescriptor is one title's published private artwork state. Identities
// are canonical positive decimal strings; no byte path or credential is
// exposed.
type ArtworkDescriptor struct {
	TitleID    string           `json:"titleId" pattern:"^[1-9][0-9]*$"`
	Kind       string           `json:"kind" enum:"poster,backdrop,still,profile,logo"`
	Revision   string           `json:"revision" pattern:"^[1-9][0-9]*$"`
	ClearEpoch string           `json:"clearEpoch" pattern:"^[1-9][0-9]*$"`
	State      string           `json:"state" enum:"final,temporary,generated,pending,failed,uncertain"`
	Source     *ArtworkSource   `json:"source,omitempty"`
	Variants   []ArtworkVariant `json:"variants" nullable:"false"`
}

type ArtworkInput struct {
	TitleID string `path:"titleId" pattern:"^[1-9][0-9]*$" maxLength:"19"`
	Kind    string `path:"kind" enum:"poster,backdrop,still,profile,logo"`
}

type ArtworkOutput struct {
	Body ArtworkDescriptor
}

func (h *handlers) getArtwork(ctx context.Context, in *ArtworkInput) (*ArtworkOutput, error) {
	if _, err := artworkReader(ctx); err != nil {
		return nil, err
	}
	svc, ok := h.svc.(ArtworkService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	titleID, err := strconv.ParseInt(in.TitleID, 10, 64)
	if err != nil || titleID < 1 {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	kind, ok := media.ParseKind(in.Kind)
	if !ok {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	descriptor, err := svc.ArtworkDescriptor(ctx, titleID, kind)
	if err != nil {
		return nil, ArtworkProblem(err)
	}
	return &ArtworkOutput{Body: apiArtworkDescriptor(descriptor)}, nil
}

func apiArtworkDescriptor(d media.Descriptor) ArtworkDescriptor {
	out := ArtworkDescriptor{
		TitleID:    strconv.FormatInt(d.TitleID, 10),
		Kind:       media.KindName(d.Kind),
		Revision:   strconv.FormatInt(max(1, d.Revision), 10),
		ClearEpoch: strconv.FormatInt(max(1, d.ClearEpoch), 10),
		State:      string(d.State),
		Variants:   make([]ArtworkVariant, 0, len(d.Variants)),
	}
	if d.Source != nil {
		out.Source = &ArtworkSource{
			Provider: d.Source.Provider, ProviderID: d.Source.ProviderID,
			SourceRevision: d.Source.SourceRevision, AttributionText: d.Source.AttributionText,
			AttributionLinkID: d.Source.AttributionLinkID,
		}
	}
	for _, variant := range d.Variants {
		out.Variants = append(out.Variants, ArtworkVariant{
			Width: variant.Width, Height: variant.Height, Codec: codecName(variant.Codec),
			RecipeVersion: variant.RecipeVersion, ContentSHA256: variant.ContentSHA256, URL: variant.URL,
		})
	}
	return out
}

func codecName(codec media.Codec) string {
	if codec == media.CodecJPEG {
		return "jpeg"
	}
	return "avif"
}

func artworkReader(ctx context.Context) (auth.Principal, error) {
	p, ok := auth.PrincipalFrom(ctx)
	if !ok {
		return auth.Principal{}, NewProblem(http.StatusUnauthorized, "unauthenticated")
	}
	if !p.Has(auth.RightLibraryRead) {
		return auth.Principal{}, NewProblem(http.StatusForbidden, "forbidden")
	}
	return p, nil
}

// ArtworkProblem is the one mapping from a publication refusal to the shared
// Problem model, used by the descriptor operation and the image route.
func ArtworkProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	var refusal *media.ArtworkError
	if errors.As(err, &refusal) {
		switch refusal.Reason {
		case media.ReasonArtworkNotFound, media.ReasonArtworkRights:
			out := NewProblem(http.StatusNotFound, "artwork_unavailable")
			out.Params = ProblemParams{}
			for key, value := range refusal.Params {
				out.Params[key] = value
			}
			return out
		case media.ReasonArtworkStale:
			return NewProblem(http.StatusConflict, "artwork_stale")
		case media.ReasonArtworkCorrupt:
			return NewProblem(http.StatusUnprocessableEntity, "artwork_corrupt")
		}
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

// WriteArtworkProblem writes the one mapped refusal for the image route, so the
// bytes route and the descriptor operation cannot drift.
func WriteArtworkProblem(w http.ResponseWriter, err error) {
	if problem, ok := ArtworkProblem(err).(*Problem); ok {
		WriteProblem(w, problem, nil)
		return
	}
	WriteProblem(w, NewProblem(http.StatusInternalServerError, "internal_error"), nil)
}

// artworkOperations registers the private descriptor read. The image bytes have
// their own fixed same-origin route, so this document names identity and state
// without carrying a byte body.
func artworkOperations(h *handlers) []operation {
	return []operation{{
		op: huma.Operation{OperationID: "getArtwork", Method: http.MethodGet,
			Path: Prefix + "/artwork/{titleId}/{kind}", Summary: "Read a title's published artwork",
			Tags: []string{"artwork"}},
		register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getArtwork) },
		class:    ClassPrincipal, right: auth.RightLibraryRead,
		errors: map[int][]string{
			http.StatusUnprocessableEntity: {"validation_failed"},
			http.StatusUnauthorized:        {"unauthenticated", "credential_invalid"},
			http.StatusForbidden:           {"forbidden"},
			http.StatusNotFound:            {"artwork_unavailable"},
			http.StatusConflict:            {"artwork_stale"},
			http.StatusServiceUnavailable:  {"draining", "recovering"},
		},
	}}
}
