package api

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/library"
)

// SeriesDetailService is the selected-slot detail capability. The concrete
// Server opens the authorized caller snapshot and runs the Library lower
// reads inside it; a composition without it answers recovering.
type SeriesDetailService interface {
	SeriesDetail(context.Context, library.SeriesDetailQuery) (library.SeriesDetail, error)
	SeriesEpisodes(context.Context, library.SeriesDetailQuery) (library.EpisodePage, error)
}

// SeriesSeasonView is one season's selected-slot counts.
type SeriesSeasonView struct {
	Season         int   `json:"season" minimum:"0" maximum:"9999"`
	Total          int64 `json:"total" minimum:"0"`
	Monitored      int64 `json:"monitored" minimum:"0"`
	Available      int64 `json:"available" minimum:"0"`
	Remaining      int64 `json:"remaining" minimum:"0"`
	UnknownAir     int64 `json:"unknownAir" minimum:"0"`
	ConflictingAir int64 `json:"conflictingAir" minimum:"0"`
}

// SeriesCastMember is one source-qualified cast fact.
type SeriesCastMember struct {
	Name       string `json:"name"`
	Character  string `json:"character,omitempty"`
	Provider   string `json:"provider"`
	ProviderID string `json:"providerId"`
}

// SeriesSlotStatsView is the selected slot's statistics at one boundary.
type SeriesSlotStatsView struct {
	TotalEpisodes            int64 `json:"totalEpisodes" minimum:"0"`
	MonitoredEpisodes        int64 `json:"monitoredEpisodes" minimum:"0"`
	DownloadedEpisodes       int64 `json:"downloadedEpisodes" minimum:"0"`
	MissingMonitoredReleased int64 `json:"missingMonitoredReleased" minimum:"0"`
	UnairedEpisodes          int64 `json:"unairedEpisodes" minimum:"0"`
	UnknownAirEpisodes       int64 `json:"unknownAirEpisodes" minimum:"0"`
	ConflictingAirEpisodes   int64 `json:"conflictingAirEpisodes" minimum:"0"`
	QueuedEpisodes           int64 `json:"queuedEpisodes" minimum:"0"`
	FileCount                int64 `json:"fileCount" minimum:"0"`
	SeasonCount              int64 `json:"seasonCount" minimum:"0"`
	ProgressKnown            bool  `json:"progressKnown"`
	ProgressNumerator        int64 `json:"progressNumerator" minimum:"0"`
	ProgressDenominator      int64 `json:"progressDenominator" minimum:"0"`
	MappingRevision          int64 `json:"mappingRevision" minimum:"0"`
	ScopeRevision            int64 `json:"scopeRevision" minimum:"0"`
	CoverageRevision         int64 `json:"coverageRevision" minimum:"0"`
	CollectionRevision       int64 `json:"collectionRevision" minimum:"0"`
}

// SeriesDetail is the selected-slot detail projection. ProviderID is
// withheld whole when the source header denies; CastKnown labels a cast
// list with no admitted cast fact rather than presenting it as complete.
type SeriesDetail struct {
	TitleID           int64               `json:"titleId" minimum:"1"`
	Name              string              `json:"name"`
	MetadataID        string              `json:"metadataId"`
	SlotID            int64               `json:"slotId" minimum:"1"`
	SlotLabel         string              `json:"slotLabel"`
	SlotProfile       string              `json:"slotProfile"`
	Primary           bool                `json:"primary"`
	Provider          string              `json:"provider,omitempty"`
	ProviderID        string              `json:"providerId,omitempty"`
	SourceState       string              `json:"sourceState" enum:"current,denied,unavailable"`
	HeaderDenied      bool                `json:"headerDenied"`
	Partial           bool                `json:"partial"`
	AuthorityRevision int64               `json:"authorityRevision" minimum:"0"`
	MappingRevision   int64               `json:"mappingRevision" minimum:"0"`
	Seasons           []SeriesSeasonView  `json:"seasons" nullable:"false"`
	Cast              []SeriesCastMember  `json:"cast" nullable:"false"`
	CastKnown         bool                `json:"castKnown"`
	Stats             SeriesSlotStatsView `json:"stats"`
}

// SeriesEpisodeRow is one selected-slot episode. Name/Overview are absent
// when the source fact is unknown or withheld.
type SeriesEpisodeRow struct {
	EpisodeID    int64     `json:"episodeId" minimum:"1"`
	RowRevision  int64     `json:"rowRevision" minimum:"0"`
	Season       int       `json:"season" minimum:"0" maximum:"9999"`
	Number       int       `json:"number" minimum:"0" maximum:"99999"`
	Name         *string   `json:"name,omitempty"`
	Overview     *string   `json:"overview,omitempty"`
	Air          AirValue  `json:"air"`
	Desired      bool      `json:"desired"`
	Available    bool      `json:"available"`
	Remaining    bool      `json:"remaining"`
	State        string    `json:"state"`
	Reason       string    `json:"reason,omitempty"`
	Premiere     FactValue `json:"premiere"`
	Finale       FactValue `json:"finale"`
	Special      FactValue `json:"special"`
	AirConflict  bool      `json:"airConflict"`
	HeaderDenied bool      `json:"headerDenied"`
}

// SeriesEpisodePage is one keyset page of a series' episodes.
type SeriesEpisodePage struct {
	Items        []SeriesEpisodeRow `json:"items" nullable:"false"`
	Total        int64              `json:"total" minimum:"0"`
	SlotID       int64              `json:"slotId" minimum:"1"`
	NextCursor   *string            `json:"nextCursor,omitempty"`
	HeaderDenied bool               `json:"headerDenied"`
}

type seriesDetailInput struct {
	ID             int64  `path:"id" minimum:"1"`
	SlotID         int64  `query:"slotId,omitempty" minimum:"0"`
	EvaluationZone string `query:"evaluationZone,omitempty" maxLength:"128"`
}

type seriesDetailOutput struct {
	Body SeriesDetail
}

type seriesEpisodesInput struct {
	ID             int64  `path:"id" minimum:"1"`
	SlotID         int64  `query:"slotId,omitempty" minimum:"0"`
	Season         string `query:"season,omitempty" pattern:"^[0-9]*$"`
	Limit          int    `query:"limit,omitempty" minimum:"1" maximum:"500" default:"50"`
	Cursor         string `query:"cursor,omitempty" maxLength:"8192"`
	EvaluationZone string `query:"evaluationZone,omitempty" maxLength:"128"`
}

type seriesEpisodesOutput struct {
	Body SeriesEpisodePage
}

func seriesDetailServiceFor(h *handlers) (SeriesDetailService, error) {
	svc, ok := h.svc.(SeriesDetailService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func (h *handlers) getSeriesDetail(ctx context.Context, in *seriesDetailInput) (*seriesDetailOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesDetailServiceFor(h)
	if err != nil {
		return nil, err
	}
	d, err := svc.SeriesDetail(ctx, library.SeriesDetailQuery{
		TitleID: in.ID, SlotID: in.SlotID, EvaluationZone: in.EvaluationZone,
	})
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &seriesDetailOutput{Body: apiSeriesDetail(d)}, nil
}

func (h *handlers) getSeriesEpisodes(ctx context.Context, in *seriesEpisodesInput) (*seriesEpisodesOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesDetailServiceFor(h)
	if err != nil {
		return nil, err
	}
	season, serr := wantedSeason(in.Season)
	if serr != nil {
		return nil, seriesProblem(serr)
	}
	page, err := svc.SeriesEpisodes(ctx, library.SeriesDetailQuery{
		TitleID: in.ID, SlotID: in.SlotID, Season: season, Limit: in.Limit,
		Cursor: in.Cursor, EvaluationZone: in.EvaluationZone,
	})
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &seriesEpisodesOutput{Body: apiSeriesEpisodePage(page)}, nil
}

func apiSeriesDetail(d library.SeriesDetail) SeriesDetail {
	seasons := make([]SeriesSeasonView, 0, len(d.Seasons))
	for _, s := range d.Seasons {
		seasons = append(seasons, SeriesSeasonView{
			Season: s.Season, Total: s.Total, Monitored: s.Monitored,
			Available: s.Available, Remaining: s.Remaining,
			UnknownAir: s.UnknownAir, ConflictingAir: s.ConflictingAir,
		})
	}
	cast := make([]SeriesCastMember, 0, len(d.Cast))
	for _, c := range d.Cast {
		cast = append(cast, SeriesCastMember{Name: c.Name, Character: c.Character, Provider: c.Provider, ProviderID: c.ProviderID})
	}
	st := d.SlotStats
	return SeriesDetail{
		TitleID: d.TitleID, Name: d.Name, MetadataID: d.MetadataID,
		SlotID: d.SlotID, SlotLabel: d.SlotLabel, SlotProfile: d.SlotProfile, Primary: d.Primary,
		Provider: d.Provider, ProviderID: d.ProviderID, SourceState: d.SourceState,
		HeaderDenied: d.HeaderDenied, Partial: d.Partial,
		AuthorityRevision: d.AuthorityRevision, MappingRevision: d.MappingRevision,
		Seasons: seasons, Cast: cast, CastKnown: d.CastKnown,
		Stats: SeriesSlotStatsView{
			TotalEpisodes: st.TotalEpisodes, MonitoredEpisodes: st.MonitoredEpisodes,
			DownloadedEpisodes: st.DownloadedEpisodes, MissingMonitoredReleased: st.MissingMonitoredReleased,
			UnairedEpisodes: st.UnairedEpisodes, UnknownAirEpisodes: st.UnknownAirEpisodes,
			ConflictingAirEpisodes: st.ConflictingAirEpisodes, QueuedEpisodes: st.QueuedEpisodes,
			FileCount: st.FileCount, SeasonCount: st.SeasonCount,
			ProgressKnown: st.Progress.Known, ProgressNumerator: st.Progress.Numerator,
			ProgressDenominator: st.Progress.Denominator,
			MappingRevision:     st.MappingRevision, ScopeRevision: st.ScopeRevision,
			CoverageRevision: st.CoverageRevision, CollectionRevision: st.CollectionRevision,
		},
	}
}

func apiSeriesEpisodePage(page library.EpisodePage) SeriesEpisodePage {
	items := make([]SeriesEpisodeRow, 0, len(page.Items))
	for _, r := range page.Items {
		items = append(items, SeriesEpisodeRow{
			EpisodeID: r.EpisodeID, RowRevision: r.RowRevision, Season: r.Season, Number: r.Number,
			Name: r.Name, Overview: r.Overview, Air: apiAir(r.Air),
			Desired: r.Desired, Available: r.Available, Remaining: r.Remaining,
			State: r.State, Reason: r.Reason,
			Premiere:    FactValue{Known: r.Premiere.Known, Value: r.Premiere.Value},
			Finale:      FactValue{Known: r.Finale.Known, Value: r.Finale.Value},
			Special:     FactValue{Known: r.Special.Known, Value: r.Special.Value},
			AirConflict: r.AirConflict, HeaderDenied: r.HeaderDenied,
		})
	}
	var next *string
	if page.NextCursor != "" {
		next = &page.NextCursor
	}
	return SeriesEpisodePage{Items: items, Total: page.Total, SlotID: page.SlotID, NextCursor: next, HeaderDenied: page.HeaderDenied}
}

// SeriesCalendarService is the bounded civil-window calendar capability.
type SeriesCalendarService interface {
	SeriesCalendar(context.Context, library.CalendarQuery) (library.CalendarPage, error)
}

// CalendarInterval is the civil window resolved in the query zone.
// StartUTC/EndUTCExcl come from civil midnights, never fixed 24h steps.
type CalendarInterval struct {
	StartDate        string `json:"startDate"`
	EndDateExclusive string `json:"endDateExclusive"`
	Zone             string `json:"zone"`
	StartUTC         int64  `json:"startUtc" minimum:"0"`
	EndUTCExcl       int64  `json:"endUtcExcl" minimum:"0"`
}

// CalendarItem is one airing in the window. Unknown rows appear only in
// the unknown scope with no display day/time; date-only rows keep their
// source date and never gain a viewer time.
type CalendarItem struct {
	TitleID      int64    `json:"titleId" minimum:"1"`
	TitleName    string   `json:"titleName"`
	SlotID       int64    `json:"slotId" minimum:"1"`
	EpisodeID    int64    `json:"episodeId" minimum:"1"`
	RowRevision  int64    `json:"rowRevision" minimum:"0"`
	Season       int      `json:"season" minimum:"0" maximum:"9999"`
	Number       int      `json:"number" minimum:"0" maximum:"99999"`
	Name         *string  `json:"name,omitempty"`
	Air          AirValue `json:"air"`
	DisplayDay   string   `json:"displayDay,omitempty"`
	DisplayTime  string   `json:"displayTime,omitempty"`
	DisplayZone  string   `json:"displayZone,omitempty"`
	Group        string   `json:"group" enum:"timed,date_only,unknown"`
	Desired      bool     `json:"desired"`
	Available    bool     `json:"available"`
	Remaining    bool     `json:"remaining"`
	State        string   `json:"state"`
	HeaderDenied bool     `json:"headerDenied"`
}

// CalendarPage is one keyset page of the window plus exact totals.
type CalendarPage struct {
	Items        []CalendarItem   `json:"items" nullable:"false"`
	Total        int64            `json:"total" minimum:"0"`
	UnknownTotal int64            `json:"unknownTotal" minimum:"0"`
	Interval     CalendarInterval `json:"interval"`
	EvaluatedAt  int64            `json:"evaluatedAt" minimum:"0"`
	NextCursor   *string          `json:"nextCursor,omitempty"`
}

type seriesCalendarInput struct {
	View      string `query:"view,omitempty" enum:"week,agenda" default:"agenda"`
	StartDate string `query:"startDate" required:"true" pattern:"^[0-9]{4}-[0-9]{2}-[0-9]{2}$"`
	Days      int    `query:"days,omitempty" minimum:"0" maximum:"31"`
	Zone      string `query:"zone,omitempty" maxLength:"128"`
	LibraryID int64  `query:"libraryId,omitempty" minimum:"0"`
	SlotKey   string `query:"slotKey,omitempty" maxLength:"32"`
	TitleID   int64  `query:"titleId,omitempty" minimum:"0"`
	State     string `query:"state,omitempty" enum:"all,desired,remaining" default:"all"`
	Precision string `query:"precision,omitempty" enum:"scheduled,unknown" default:"scheduled"`
	Limit     int    `query:"limit,omitempty" minimum:"1" maximum:"500" default:"50"`
	Cursor    string `query:"cursor,omitempty" maxLength:"8192"`
}

type seriesCalendarOutput struct {
	Body CalendarPage
}

func seriesCalendarServiceFor(h *handlers) (SeriesCalendarService, error) {
	svc, ok := h.svc.(SeriesCalendarService)
	if !ok {
		return nil, NewProblem(http.StatusServiceUnavailable, "recovering")
	}
	return svc, nil
}

func (h *handlers) getSeriesCalendar(ctx context.Context, in *seriesCalendarInput) (*seriesCalendarOutput, error) {
	if _, err := movieReader(ctx); err != nil {
		return nil, err
	}
	svc, err := seriesCalendarServiceFor(h)
	if err != nil {
		return nil, err
	}
	page, err := svc.SeriesCalendar(ctx, library.CalendarQuery{
		View: in.View, StartDate: in.StartDate, Days: in.Days, Zone: in.Zone,
		LibraryID: in.LibraryID, SlotKey: in.SlotKey, TitleID: in.TitleID,
		State: in.State, Precision: in.Precision, Limit: in.Limit, Cursor: in.Cursor,
	})
	if err != nil {
		return nil, seriesProblem(err)
	}
	return &seriesCalendarOutput{Body: apiCalendarPage(page)}, nil
}

func apiCalendarPage(page library.CalendarPage) CalendarPage {
	items := make([]CalendarItem, 0, len(page.Items))
	for _, r := range page.Items {
		items = append(items, CalendarItem{
			TitleID: r.TitleID, TitleName: r.TitleName, SlotID: r.SlotID,
			EpisodeID: r.EpisodeID, RowRevision: r.RowRevision, Season: r.Season, Number: r.Number,
			Name: r.Name, Air: apiAir(r.Air),
			DisplayDay: r.DisplayDay, DisplayTime: r.DisplayTime, DisplayZone: r.DisplayZone,
			Group: r.Group, Desired: r.Desired, Available: r.Available, Remaining: r.Remaining,
			State: r.State, HeaderDenied: r.HeaderDenied,
		})
	}
	var next *string
	if page.NextCursor != "" {
		next = &page.NextCursor
	}
	return CalendarPage{
		Items: items, Total: page.Total, UnknownTotal: page.UnknownTotal,
		Interval: CalendarInterval{
			StartDate: page.Interval.StartDate, EndDateExclusive: page.Interval.EndDateExclusive,
			Zone: page.Interval.Zone, StartUTC: page.Interval.StartUTC, EndUTCExcl: page.Interval.EndUTCExcl,
		},
		EvaluatedAt: page.EvaluatedAt, NextCursor: next,
	}
}

// seriesCalendarOperations registers the series calendar surface.
func seriesCalendarOperations(h *handlers) []operation {
	readErr := map[int][]string{
		400: {"secret_in_url", "cursor_invalid"}, 401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden"}, 404: {"series_not_found"},
		409: {"cursor_stale"}, 410: {"rights_unavailable"},
		422: {"validation_failed"}, 502: {"upstream_unavailable"}, 503: {"draining", "recovering", "dependency_unavailable"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getSeriesCalendar", Method: http.MethodGet, Path: Prefix + "/calendar/series", Summary: "Page series calendar in one civil window", Tags: []string{"series"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getSeriesCalendar) }, class: ClassPrincipal, right: auth.RightLibraryRead, errors: readErr,
		},
	}
}

// seriesDetailOperations registers the selected-slot detail surface.
func seriesDetailOperations(h *handlers) []operation {
	readErr := map[int][]string{
		400: {"secret_in_url", "cursor_invalid"}, 401: {"unauthenticated", "credential_invalid"},
		403: {"forbidden"}, 404: {"series_not_found"},
		409: {"cursor_stale"}, 410: {"rights_unavailable"},
		422: {"validation_failed"}, 502: {"upstream_unavailable"}, 503: {"draining", "recovering", "dependency_unavailable"},
	}
	return []operation{
		{
			op:       huma.Operation{OperationID: "getSeriesDetail", Method: http.MethodGet, Path: Prefix + "/series/{id}", Summary: "Read selected-slot series detail", Tags: []string{"series"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getSeriesDetail) }, class: ClassPrincipal, right: auth.RightLibraryRead, errors: readErr,
		},
		{
			op:       huma.Operation{OperationID: "getSeriesEpisodes", Method: http.MethodGet, Path: Prefix + "/series/{id}/episodes", Summary: "Page selected-slot series episodes", Tags: []string{"series"}},
			register: func(a huma.API, op huma.Operation) { huma.Register(a, op, h.getSeriesEpisodes) }, class: ClassPrincipal, right: auth.RightLibraryRead, errors: readErr,
		},
	}
}
