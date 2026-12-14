package api

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
	"github.com/danielgtaylor/huma/v2"
)

// AnimeService is the explicit-anime-scope capability. The composition
// supplies it through the concrete server; a service without it answers 503
// recovering on anime routes instead of a fabricated view.
type AnimeService interface {
	AnimeView(ctx context.Context, titleID, slotID int64) (library.AnimeFacts, error)
	AnimeSources(ctx context.Context, after *library.SourceKey, limit int) (library.AnimeSourcePage, error)
	SetAnimeDefaults(ctx context.Context, lib library.LibraryID, d library.AnimeDefaults, expectedRevision int64) (library.AnimeDefaults, error)
	SetAnimeDisplay(ctx context.Context, titleID int64, order string, expectedRevision int64) (library.AnimeDisplay, error)
}

// AnimeSourceRef is one admitted source revision as the API exposes it.
type AnimeSourceRef struct {
	Family        string `json:"family" enum:"anime_offline_database,fribb_anime_lists,anime_lists,thexem,anilist"`
	Release       string `json:"release" minLength:"1" maxLength:"128"`
	Schema        string `json:"schema" minLength:"1" maxLength:"128"`
	PayloadSHA256 string `json:"payloadSha256" pattern:"^[0-9a-f]{64}$"`
}

func animeSourceRefOf(k library.SourceKey) AnimeSourceRef {
	return AnimeSourceRef{Family: k.Family, Release: k.Release, Schema: k.Schema, PayloadSHA256: k.PayloadSHA256}
}

// AnimeAttribution is the visible source/licence notice for one family.
type AnimeAttribution struct {
	ID        string `json:"id" pattern:"^[A-Za-z0-9._:-]{1,128}$"`
	Label     string `json:"label" minLength:"1" maxLength:"256"`
	LicenceID string `json:"licenceId" pattern:"^[A-Za-z0-9._:-]{1,128}$"`
	Notice    string `json:"notice" minLength:"1" maxLength:"4096"`
	LinkID    string `json:"linkId" pattern:"^[A-Za-z0-9._:-]{1,128}$"`
}

var animeAttributions = map[string]AnimeAttribution{
	"anime_offline_database": {
		ID: "anime-offline-database", Label: "anime-offline-database", LicenceID: "ODbL-1.0",
		Notice: "Title and cross-ID data from anime-offline-database, used under the Open Database License (ODbL) 1.0.",
		LinkID: "anime-offline-database",
	},
	"fribb_anime_lists": {
		ID: "fribb-anime-lists", Label: "Fribb/anime-lists", LicenceID: "attribution-required",
		Notice: "Title data from Fribb/anime-lists, used with attribution as its terms require.",
		LinkID: "fribb-anime-lists",
	},
	"anime_lists": {
		ID: "anime-lists", Label: "Anime-Lists", LicenceID: "attribution-required",
		Notice: "Title data from Anime-Lists, used with attribution as its terms require.",
		LinkID: "anime-lists",
	},
	"thexem": {
		ID: "thexem", Label: "TheXEM", LicenceID: "attribution-required",
		Notice: "Episode numbering data from TheXEM, used with attribution as its terms require.",
		LinkID: "thexem",
	},
	"anilist": {
		ID: "anilist", Label: "AniList", LicenceID: "attribution-required",
		Notice: "Title data from AniList, used with attribution as its terms require.",
		LinkID: "anilist",
	},
}

func animeAttributionOf(family string) (AnimeAttribution, bool) {
	a, ok := animeAttributions[family]
	return a, ok
}

// AnimeCrossIDView is one namespaced cross-ID link or hold for display.
type AnimeCrossIDView struct {
	LeftNamespace  string         `json:"leftNamespace" enum:"anidb,anilist,mal,tvdb,tmdb"`
	LeftID         string         `json:"leftId" minLength:"1" maxLength:"256"`
	RightNamespace string         `json:"rightNamespace" enum:"anidb,anilist,mal,tvdb,tmdb"`
	RightID        string         `json:"rightId" minLength:"1" maxLength:"256"`
	Disposition    string         `json:"disposition" enum:"corroborated,unverified,conflict"`
	Source         AnimeSourceRef `json:"source"`
}

// AnimeAliasView is one recorded alias with provenance. An empty language is
// unknown and omitted by clients, never guessed from script or locale.
type AnimeAliasView struct {
	Text      string         `json:"text" minLength:"1" maxLength:"4096"`
	Role      string         `json:"role" enum:"primary,original,localized,romanized,synonym"`
	Language  string         `json:"language,omitempty" maxLength:"64"`
	Script    string         `json:"script,omitempty" maxLength:"4"`
	Direction string         `json:"direction" enum:"ltr,rtl,auto"`
	Ambiguity string         `json:"ambiguity" enum:"unique,collision"`
	Source    AnimeSourceRef `json:"source"`
}

// AnimeView is the explicit anime scope of one series title and slot:
// seeded property, namespaced cross-IDs, recorded aliases with provenance,
// and the attribution notices its recorded sources require.
type AnimeView struct {
	TitleID        string             `json:"titleId" pattern:"^[1-9][0-9]{0,18}$"`
	SlotID         string             `json:"slotId" pattern:"^[1-9][0-9]{0,18}$"`
	Revision       string             `json:"revision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Anime          bool               `json:"anime"`
	PreferredOrder string             `json:"preferredOrder,omitempty" enum:"absolute,seasonal"`
	CrossIDs       []AnimeCrossIDView `json:"crossIds" nullable:"false"`
	Aliases        []AnimeAliasView   `json:"aliases" nullable:"false"`
	Attributions   []AnimeAttribution `json:"attributions" nullable:"false"`
}

// AnimeSourceView is one recorded source revision with its licence notice.
type AnimeSourceView struct {
	Source      AnimeSourceRef   `json:"source"`
	Attribution AnimeAttribution `json:"attribution"`
}

// AnimeSourcePage is one keyset page of recorded sources.
type AnimeSourcePage struct {
	Items              []AnimeSourceView `json:"items" nullable:"false" maxItems:"500"`
	Total              uint32            `json:"total"`
	CollectionRevision string            `json:"collectionRevision" pattern:"^(0|[1-9][0-9]{0,18})$"`
	Changed            bool              `json:"changed"`
	NextCursor         string            `json:"nextCursor,omitempty" maxLength:"8192"`
}

// AnimeDefaultsView is one library's explicit anime defaults.
type AnimeDefaultsView struct {
	LibraryID       string   `json:"libraryId" pattern:"^[1-9][0-9]{0,18}$"`
	Enabled         bool     `json:"enabled"`
	PreferredOrder  string   `json:"preferredOrder" enum:"absolute,seasonal"`
	MetadataSources []string `json:"metadataSources" nullable:"false" minItems:"1" maxItems:"5"`
	IndexerIDs      []string `json:"indexerIds" nullable:"false" maxItems:"256"`
	Revision        string   `json:"revision" pattern:"^[1-9][0-9]{0,18}$"`
}

// AnimeDisplayView is one title's persisted numbering display.
type AnimeDisplayView struct {
	TitleID        string `json:"titleId" pattern:"^[1-9][0-9]{0,18}$"`
	PreferredOrder string `json:"preferredOrder" enum:"absolute,seasonal"`
	Revision       string `json:"revision" pattern:"^[1-9][0-9]{0,18}$"`
}

type animeDisplayPayload struct {
	PreferredOrder   string `json:"preferredOrder" enum:"absolute,seasonal"`
	ExpectedRevision int64  `json:"expectedRevision" minimum:"0"`
}

type animeDisplayBody struct {
	ID   string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Body animeDisplayPayload
}
type animeDisplayOutput struct{ Body AnimeDisplayView }

type animeViewInput struct {
	ID     string `path:"id" pattern:"^[1-9][0-9]{0,18}$" doc:"Canonical series title ID as a decimal string."`
	SlotID string `query:"slotId" pattern:"^[1-9][0-9]{0,18}$" doc:"Selected canonical slot ID as a decimal string."`
}
type animeViewOutput struct{ Body AnimeView }

type animeSourcesInput struct {
	Limit  int    `query:"limit,omitempty" minimum:"1" maximum:"500" doc:"Page size; the server default is 50."`
	Cursor string `query:"cursor,omitempty" maxLength:"8192" doc:"Opaque continuation from a previous page."`
}
type animeSourcesOutput struct{ Body AnimeSourcePage }

type animeDefaultsPayload struct {
	Enabled          bool     `json:"enabled"`
	PreferredOrder   string   `json:"preferredOrder" enum:"absolute,seasonal"`
	MetadataSources  []string `json:"metadataSources" minItems:"1" maxItems:"5"`
	IndexerIDs       []string `json:"indexerIds,omitempty" maxItems:"256"`
	ExpectedRevision int64    `json:"expectedRevision" minimum:"0"`
}

type animeDefaultsBody struct {
	LibraryID string `path:"id" pattern:"^[1-9][0-9]{0,18}$"`
	Body      animeDefaultsPayload
}
type animeDefaultsOutput struct{ Body AnimeDefaultsView }

func animeDigestOK(s string) bool {
	if len(s) != 64 {
		return false
	}
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
func parseDecimal(s string) (int64, bool) {
	if s == "" {
		return 0, false
	}
	for _, c := range []byte(s) {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	if len(s) > 1 && s[0] == '0' {
		return 0, false
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n > 0
}

type animeCursor struct {
	Key      [4]string `json:"k"`
	Revision int64     `json:"r"`
}

func encodeAnimeCursor(after library.SourceKey, revision int64) string {
	b, _ := json.Marshal(animeCursor{
		Key:      [4]string{after.Family, after.Release, after.Schema, after.PayloadSHA256},
		Revision: revision,
	})
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeAnimeCursor(s string) (animeCursor, bool) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return animeCursor{}, false
	}
	var c animeCursor
	if err := json.Unmarshal(b, &c); err != nil {
		return animeCursor{}, false
	}
	if c.Key[0] == "" || c.Revision < 0 {
		return animeCursor{}, false
	}
	return c, true
}

func animeProblem(err error) error {
	var problem *Problem
	if errors.As(err, &problem) {
		return err
	}
	switch {
	case errors.Is(err, auth.ErrSessionInvalid):
		return NewProblem(http.StatusUnauthorized, "credential_invalid")
	case errors.Is(err, auth.ErrForbidden):
		return NewProblem(http.StatusForbidden, "forbidden")
	case errors.Is(err, library.ErrNotFound):
		return NewProblem(http.StatusNotFound, "title_not_found")
	case errors.Is(err, library.ErrIdentityConflict):
		return NewProblem(http.StatusConflict, "revision_conflict")
	case errors.Is(err, library.ErrInvalidInput):
		return NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	return NewProblem(http.StatusInternalServerError, "internal_error")
}

func animeServiceFor(h *handlers) (AnimeService, error) {
	svc, ok := h.svc.(AnimeService)
	if !ok || svc == nil {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func animeViewOf(f library.AnimeFacts) AnimeView {
	out := AnimeView{
		TitleID:      strconv.FormatInt(int64(f.TitleID), 10),
		SlotID:       strconv.FormatInt(int64(f.SlotID), 10),
		Revision:     "0",
		Anime:        f.HasProperty,
		CrossIDs:     []AnimeCrossIDView{},
		Aliases:      []AnimeAliasView{},
		Attributions: []AnimeAttribution{},
	}
	if f.HasProperty {
		out.Revision = strconv.FormatInt(f.Property.Revision, 10)
		out.PreferredOrder = f.Property.PreferredOrder
	}
	seen := map[string]bool{}
	addAttribution := func(family string) {
		if seen[family] {
			return
		}
		seen[family] = true
		if a, ok := animeAttributionOf(family); ok {
			out.Attributions = append(out.Attributions, a)
		}
	}
	for _, c := range f.CrossIDs {
		out.CrossIDs = append(out.CrossIDs, AnimeCrossIDView{
			LeftNamespace: c.Left.Namespace, LeftID: c.Left.ID,
			RightNamespace: c.Right.Namespace, RightID: c.Right.ID,
			Disposition: c.Disposition, Source: animeSourceRefOf(c.Source),
		})
		addAttribution(c.Source.Family)
	}
	for _, a := range f.Aliases {
		out.Aliases = append(out.Aliases, AnimeAliasView{
			Text: a.Text, Role: a.Role, Language: a.Language, Script: a.Script,
			Direction: a.Direction, Ambiguity: a.Ambiguity, Source: animeSourceRefOf(a.Source),
		})
		addAttribution(a.Source.Family)
	}
	return out
}

func (h *handlers) getAnimeView(ctx context.Context, in *animeViewInput) (*animeViewOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, err := animeServiceFor(h)
	if err != nil {
		return nil, err
	}
	titleID, ok1 := parseDecimal(in.ID)
	slotID, ok2 := parseDecimal(in.SlotID)
	if !ok1 || !ok2 {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	facts, err := svc.AnimeView(ctx, titleID, slotID)
	if err != nil {
		return nil, animeProblem(err)
	}
	return &animeViewOutput{Body: animeViewOf(facts)}, nil
}

func (h *handlers) listAnimeSources(ctx context.Context, in *animeSourcesInput) (*animeSourcesOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, err := animeServiceFor(h)
	if err != nil {
		return nil, err
	}
	limit := in.Limit
	if limit == 0 {
		limit = 50
	}
	var after *library.SourceKey
	var cursorRev int64 = -1
	if in.Cursor != "" {
		c, ok := decodeAnimeCursor(in.Cursor)
		if !ok {
			return nil, NewProblem(http.StatusBadRequest, "cursor_invalid")
		}
		if !animeDigestOK(c.Key[3]) {
			return nil, NewProblem(http.StatusBadRequest, "cursor_invalid")
		}
		after = &library.SourceKey{Family: c.Key[0], Release: c.Key[1], Schema: c.Key[2], PayloadSHA256: c.Key[3]}
		cursorRev = c.Revision
	}
	page, err := svc.AnimeSources(ctx, after, limit)
	if err != nil {
		return nil, animeProblem(err)
	}
	if cursorRev >= 0 && cursorRev != page.Revision {
		return nil, NewProblem(http.StatusConflict, "cursor_stale")
	}
	out := AnimeSourcePage{
		Items:              []AnimeSourceView{},
		Total:              page.Total,
		CollectionRevision: strconv.FormatInt(page.Revision, 10),
		Changed:            cursorRev >= 0 && false,
	}
	for _, s := range page.Sources {
		item := AnimeSourceView{Source: animeSourceRefOf(s)}
		if a, ok := animeAttributionOf(s.Family); ok {
			item.Attribution = a
		}
		out.Items = append(out.Items, item)
	}
	if page.NextAfter != nil {
		out.NextCursor = encodeAnimeCursor(*page.NextAfter, page.Revision)
	}
	return &animeSourcesOutput{Body: out}, nil
}

func (h *handlers) putAnimeDefaults(ctx context.Context, in *animeDefaultsBody) (*animeDefaultsOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := animeServiceFor(h)
	if err != nil {
		return nil, err
	}
	libID, ok := parseDecimal(in.LibraryID)
	if !ok {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	d := library.AnimeDefaults{
		Enabled: in.Body.Enabled, PreferredOrder: in.Body.PreferredOrder,
		MetadataSources: in.Body.MetadataSources, IndexerIDs: in.Body.IndexerIDs,
	}
	if d.IndexerIDs == nil {
		d.IndexerIDs = []string{}
	}
	got, err := svc.SetAnimeDefaults(ctx, library.LibraryID(libID), d, in.Body.ExpectedRevision)
	if err != nil {
		return nil, animeProblem(err)
	}
	return &animeDefaultsOutput{Body: AnimeDefaultsView{
		LibraryID: strconv.FormatInt(libID, 10), Enabled: got.Enabled,
		PreferredOrder: got.PreferredOrder, MetadataSources: got.MetadataSources,
		IndexerIDs: got.IndexerIDs, Revision: strconv.FormatInt(got.Revision, 10),
	}}, nil
}

func (h *handlers) patchAnimeDisplay(ctx context.Context, in *animeDisplayBody) (*animeDisplayOutput, error) {
	if err := movieManager(ctx); err != nil {
		return nil, err
	}
	svc, err := animeServiceFor(h)
	if err != nil {
		return nil, err
	}
	titleID, ok := parseDecimal(in.ID)
	if !ok {
		return nil, NewProblem(http.StatusUnprocessableEntity, "validation_failed")
	}
	got, err := svc.SetAnimeDisplay(ctx, titleID, in.Body.PreferredOrder, in.Body.ExpectedRevision)
	if err != nil {
		return nil, animeProblem(err)
	}
	return &animeDisplayOutput{Body: AnimeDisplayView{
		TitleID:        strconv.FormatInt(int64(got.TitleID), 10),
		PreferredOrder: got.PreferredOrder,
		Revision:       strconv.FormatInt(got.Revision, 10),
	}}, nil
}

func animeOperations(h *handlers) []operation {
	readErr := map[int][]string{
		400: {"cursor_invalid", "secret_in_url"},
		401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden"},
		404: {"title_not_found", "slot_not_found"},
		409: {"cursor_stale", "revision_conflict"},
		422: {"validation_failed"},
		503: {"draining", "recovering", "dependency_unavailable"},
	}
	writeErr := map[int][]string{
		400: {"body_invalid", "secret_in_url"},
		401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden"},
		404: {"title_not_found"},
		409: {"revision_conflict"},
		413: {"body_too_large"},
		422: {"validation_failed"},
		503: {"draining", "recovering", "dependency_unavailable"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getAnimeView", Method: http.MethodGet, Path: Prefix + "/series/{id}/anime", Summary: "Read the explicit anime scope of one series title and slot", Tags: []string{"anime"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getAnimeView) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "listAnimeSources", Method: http.MethodGet, Path: Prefix + "/anime/sources", Summary: "List recorded anime source revisions with attribution", Tags: []string{"anime"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.listAnimeSources) }, class: ClassPrincipal, right: auth.RightLibraryRead,
			errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "patchAnimeDefaults", Method: http.MethodPatch, Path: Prefix + "/libraries/{id}/anime-defaults", Summary: "Set one library's explicit anime defaults", Tags: []string{"anime"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.putAnimeDefaults) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: writeErr,
		},
		{
			op:       huma.Operation{OperationID: "patchAnimeDisplay", Method: http.MethodPatch, Path: Prefix + "/series/{id}/anime/display", Summary: "Persist one title's absolute/seasonal numbering display", Tags: []string{"anime"}, MaxBodyBytes: nativeJSONBodyBytes},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.patchAnimeDisplay) }, class: ClassPrincipal, right: auth.RightLibraryManage,
			errors: writeErr,
		},
	}
}
