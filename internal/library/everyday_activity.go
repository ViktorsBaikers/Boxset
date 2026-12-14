package library

import (
	"context"
	"database/sql"
	"fmt"
)

// Administrative Activity packs and history over the original queue
// owners. These types are minimized read projections of the rows the
// queue machine already wrote (queue.QueueItem/QueueReview,
// queue.HistoryEntry, queue.BlocklistEntry); library cannot import
// queue, so the server/api seam copies those fields verbatim and this
// file owns only the everyday shape: which group a page belongs to,
// which closed row variant each item is, and what provenance was
// actually present. Fields the source rows do not carry (declared
// work state enum, operation namespace, revision, completion
// receipt, seeding) stay unknown/null rather than being invented
// from counts, names or timestamps.

// EverydayWorkGroups is the closed set of administrative groups.
var everydayWorkGroups = map[string]bool{
	"queue":     true,
	"history":   true,
	"blocklist": true,
}

// EverydayWorkQuery is one bounded administrative read. Group is
// server-derived from the route; a caller-supplied group that
// disagrees is refused, never silently re-scoped.
type EverydayWorkQuery struct {
	Group       string
	TitleID     int64
	After       int64
	BeforeTime  int64
	BeforeID    int64
	Limit       int
	ReviewAfter int64
	ReviewLimit int
}

// ValidateEverydayWorkQuery refuses an unknown group or an unbounded
// page before any row is read.
func ValidateEverydayWorkQuery(q EverydayWorkQuery) error {
	if !everydayWorkGroups[q.Group] {
		return fmt.Errorf("%w: work group %q", ErrInvalidInput, q.Group)
	}
	if q.Limit < 1 || q.Limit > 500 {
		return fmt.Errorf("%w: work limit", ErrInvalidInput)
	}
	if q.After < 0 || q.BeforeTime < 0 || q.BeforeID < 0 || q.ReviewAfter < 0 || q.TitleID < 0 {
		return fmt.Errorf("%w: work cursor", ErrInvalidInput)
	}
	if q.ReviewLimit < 0 || q.ReviewLimit > 500 {
		return fmt.Errorf("%w: work review limit", ErrInvalidInput)
	}
	return nil
}

// EverydayTargets is the genuine target relation one row carries.
// A nil component means the source row named none; titleId alone
// (imported title with nullable slot) is preserved as-is.
type EverydayTargets struct {
	TitleID        *int64 `json:"titleId,omitempty"`
	SlotID         *int64 `json:"slotId,omitempty"`
	EpisodeID      *int64 `json:"episodeId,omitempty"`
	RequiredPartID *int64 `json:"requiredPartId,omitempty"`
}

// EverydayWorkRow is one tracked queue item or one restored client
// observation. Kind discriminates the variant: acquisition rows name
// their selected work, client_observation rows name the client's own
// observation and no operation, title, slot or selection. Seeding is
// unknown and completion is null until an original receipt proves
// them; cleanup comes from the queue's own cleanup projection.
type EverydayWorkRow struct {
	Kind            string          `json:"kind"`
	ID              int64           `json:"id"`
	ClientID        string          `json:"clientId"`
	SelectedWorkID  *int64          `json:"selectedWorkId,omitempty"`
	ItemID          string          `json:"itemId"`
	Protocol        string          `json:"protocol,omitempty"`
	Name            string          `json:"name,omitempty"`
	SizeBytes       int64           `json:"sizeBytes"`
	State           string          `json:"state"`
	Reason          string          `json:"reason,omitempty"`
	Code            string          `json:"code,omitempty"`
	Review          bool            `json:"review"`
	Reconcile       bool            `json:"reconcile"`
	CompletedAt     *int64          `json:"completedAt,omitempty"`
	ImportStartedAt *int64          `json:"importStartedAt,omitempty"`
	UpdatedAt       int64           `json:"updatedAt,omitempty"`
	Targets         EverydayTargets `json:"targets"`
	Seeding         string          `json:"seeding"`
	Cleanup         string          `json:"cleanup"`
	CompletionKnown bool            `json:"completionKnown"`
}

// EverydayWorkPage is the queue group page.
type EverydayWorkPage struct {
	Group       string            `json:"group"`
	Items       []EverydayWorkRow `json:"items"`
	Review      []EverydayWorkRow `json:"review,omitempty"`
	Total       int64             `json:"total"`
	More        bool              `json:"more"`
	ReviewTotal int64             `json:"reviewTotal"`
	ReviewMore  bool              `json:"reviewMore"`
	ReviewNext  int64             `json:"reviewNext,omitempty"`
	Handoffs    []EverydayHandoff `json:"handoffs,omitempty"`
	HandoffMore bool              `json:"handoffMore,omitempty"`
	Cleanups    []EverydayCleanup `json:"cleanups,omitempty"`
}

// EverydayHandoff is the redacted handoff projection verbatim.
type EverydayHandoff struct {
	ID              int64  `json:"id"`
	ClientID        string `json:"clientId"`
	Kind            string `json:"kind"`
	State           string `json:"state"`
	DownstreamState string `json:"downstreamState"`
	Reason          string `json:"reason,omitempty"`
	ObjectCount     int64  `json:"objectCount"`
	AgeSeconds      int64  `json:"ageSeconds"`
	CreatedAt       int64  `json:"createdAt"`
}

// EverydayCleanup is one completed work's cleanup consequence verbatim.
type EverydayCleanup struct {
	SelectedWorkID     int64  `json:"selectedWorkId"`
	Variant            string `json:"variant"`
	State              string `json:"state,omitempty"`
	CleanupIntentID    *int64 `json:"cleanupIntentId,omitempty"`
	RemovalOperationID *int64 `json:"removalOperationId,omitempty"`
	ProducerDigest     string `json:"producerDigest,omitempty"`
}

// EverydayImportedOrigin is the source event identity verbatim.
type EverydayImportedOrigin struct {
	Source         string `json:"source"`
	SourceID       string `json:"sourceId"`
	SourceRevision string `json:"sourceRevision,omitempty"`
	ProvenanceHash string `json:"provenanceHash,omitempty"`
}

// EverydayProvenance is retained source attribution verbatim.
type EverydayProvenance struct {
	Owner          string `json:"owner"`
	Source         string `json:"source"`
	SourceID       string `json:"sourceId,omitempty"`
	SourceRevision string `json:"sourceRevision,omitempty"`
	InputSHA256    string `json:"inputSha256,omitempty"`
	ObservedAt     int64  `json:"observedAt,omitempty"`
}

// EverydayHistoryProfile is the retained profile binding verbatim.
type EverydayHistoryProfile struct {
	ID             string             `json:"id"`
	Revision       int64              `json:"revision"`
	Family         string             `json:"family"`
	Representation string             `json:"representation"`
	ContractDigest string             `json:"contractDigest"`
	Provenance     EverydayProvenance `json:"provenance"`
}

// EverydayImportedRelease is the complete release facts verbatim.
type EverydayImportedRelease struct {
	Title        string `json:"title"`
	Year         int    `json:"year,omitempty"`
	Quality      string `json:"quality,omitempty"`
	Source       string `json:"source,omitempty"`
	Codec        string `json:"codec,omitempty"`
	ReleaseGroup string `json:"releaseGroup,omitempty"`
	IndexerName  string `json:"indexerName,omitempty"`
	Protocol     string `json:"protocol,omitempty"`
	SizeBytes    int64  `json:"sizeBytes,omitempty"`
	Language     string `json:"language,omitempty"`
}

// EverydayImportedDownload is the complete client facts verbatim.
type EverydayImportedDownload struct {
	Client        string `json:"client"`
	ClientItemID  string `json:"clientItemId,omitempty"`
	Category      string `json:"category,omitempty"`
	CompletedAt   int64  `json:"completedAt,omitempty"`
	ContentPath   string `json:"contentPath,omitempty"`
	SizeBytes     int64  `json:"sizeBytes,omitempty"`
	DownloadBytes int64  `json:"downloadBytes,omitempty"`
}

// EverydayImportedMapping is one plural episode/part/file link verbatim.
type EverydayImportedMapping struct {
	EpisodeID      *int64 `json:"episodeId,omitempty"`
	RequiredPartID *int64 `json:"requiredPartId,omitempty"`
	FilePath       string `json:"filePath,omitempty"`
	Evidence       string `json:"evidence,omitempty"`
}

// EverydayImportedDetail is the complete imported body verbatim:
// release, download, every mapping, profile and retained nulls.
// Nothing is truncated to fit a page.
type EverydayImportedDetail struct {
	Origin         EverydayImportedOrigin    `json:"origin"`
	Release        EverydayImportedRelease   `json:"release"`
	Download       EverydayImportedDownload  `json:"download"`
	Mappings       []EverydayImportedMapping `json:"mappings"`
	Profile        *EverydayHistoryProfile   `json:"profile,omitempty"`
	RetentionRoute string                    `json:"retentionRoute,omitempty"`
	RetainedNulls  []string                  `json:"retainedNulls,omitempty"`
	Outcome        string                    `json:"outcome,omitempty"`
	Reason         string                    `json:"reason,omitempty"`
}

// EverydayHistoryRow is one durable history row. Origin is derived
// from the canonical kind (native_operation|imported_source); an
// imported row keeps its complete detail and renders no work, an
// ignored imported row stays visible with outcome ignored.
type EverydayHistoryRow struct {
	ID                int64                   `json:"id"`
	Kind              string                  `json:"kind"`
	Origin            string                  `json:"origin"`
	TitleID           int64                   `json:"titleId"`
	SlotID            *int64                  `json:"slotId,omitempty"`
	EpisodeID         *int64                  `json:"episodeId,omitempty"`
	RequiredPartID    *int64                  `json:"requiredPartId,omitempty"`
	NativeOperationID *int64                  `json:"nativeOperationId,omitempty"`
	WorkID            *int64                  `json:"workId,omitempty"`
	ImportedIdentity  string                  `json:"importedIdentity,omitempty"`
	ImportedMaterial  string                  `json:"importedMaterial,omitempty"`
	EventKey          string                  `json:"eventKey"`
	EventTime         int64                   `json:"eventTime"`
	ObservedAt        int64                   `json:"observedAt"`
	SourceHeader      string                  `json:"sourceHeader,omitempty"`
	IndexerName       *string                 `json:"indexerName,omitempty"`
	Profile           *EverydayHistoryProfile `json:"profile,omitempty"`
	RetentionRoute    string                  `json:"retentionRoute,omitempty"`
	RetainedNulls     []string                `json:"retainedNulls,omitempty"`
	Outcome           string                  `json:"outcome"`
	Reason            string                  `json:"reason,omitempty"`
	Detail            EverydayImportedDetail  `json:"detail"`
	CreatedAt         int64                   `json:"createdAt"`
}

// EverydayHistoryPage is the history group page.
type EverydayHistoryPage struct {
	Group string               `json:"group"`
	Items []EverydayHistoryRow `json:"items"`
	More  bool                 `json:"more"`
	Total int64                `json:"total"`
}

// EverydayBlocklistRow is one active blocklist row verbatim. An
// imported row keeps its material/result/relationship identity; the
// row is a prohibition only and never deletes media or history.
type EverydayBlocklistRow struct {
	ID                   int64  `json:"id"`
	TitleID              *int64 `json:"titleId,omitempty"`
	ReleaseKey           string `json:"releaseKey"`
	Title                string `json:"title"`
	Protocol             string `json:"protocol"`
	Indexer              string `json:"indexer,omitempty"`
	Infohash             string `json:"infohash,omitempty"`
	Reason               string `json:"reason"`
	Origin               string `json:"origin"`
	State                string `json:"state"`
	ImportedIdentity     string `json:"importedIdentity,omitempty"`
	ImportedMaterial     string `json:"importedMaterial,omitempty"`
	ImportedResult       string `json:"importedResult,omitempty"`
	ImportedRelationship string `json:"importedRelationship,omitempty"`
	SourceHeader         string `json:"sourceHeader,omitempty"`
	SealedAt             *int64 `json:"sealedAt,omitempty"`
	CreatedAt            int64  `json:"createdAt"`
	RemovedAt            *int64 `json:"removedAt,omitempty"`
}

// EverydayBlocklistPage is the blocklist group page.
type EverydayBlocklistPage struct {
	Group string                 `json:"group"`
	Items []EverydayBlocklistRow `json:"items"`
	Total int64                  `json:"total"`
	More  bool                   `json:"more"`
}

// EverydayWorkGroupPage is the closed group-discriminated result:
// exactly one arm is present and its group names the route it came
// from. Rows from different groups are never mixed.
type EverydayWorkGroupPage struct {
	Group     string                 `json:"group"`
	Queue     *EverydayWorkPage      `json:"queue,omitempty"`
	History   *EverydayHistoryPage   `json:"history,omitempty"`
	Blocklist *EverydayBlocklistPage `json:"blocklist,omitempty"`
}

// ReadEverydayWork is the library seam the server dispatch calls
// through its queue owner; library itself reads no queue rows here.
// It validates the query before any projection exists.
func ReadEverydayWork(_ context.Context, _ *sql.Tx, q EverydayWorkQuery) error {
	return ValidateEverydayWorkQuery(q)
}
