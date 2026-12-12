package library

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// Public fulfillment reader: one episode's committed files, history and
// Wanted facts from one snapshot, with two independent keyset cursors.
// IDs travel as decimal strings so a value above 2^53 survives JSON exactly;
// sizes travel as strings for the same reason (a real size of 0 stays "0").

// Fulfillment errors, mapped to wire codes by the API layer.
var (
	ErrFulfillmentNotFound      = errors.New("library: fulfillment_not_found")
	ErrFulfillmentCursorInvalid = errors.New("library: fulfillment_cursor_invalid")
	ErrFulfillmentCursorStale   = errors.New("library: fulfillment_cursor_stale")
	ErrFulfillmentTooLarge      = errors.New("library: fulfillment_too_large")
	ErrFulfillmentInvalidQuery  = errors.New("library: fulfillment_invalid_query")
)

const (
	fulfillmentDefaultLimit = 50
	fulfillmentMaxLimit     = 500
	fulfillmentMaxCursor    = 8192
	fulfillmentMaxEnvelope  = 1 << 20
)

// FulfillmentQuery selects one episode fulfillment page. FileCursor and
// HistoryCursor are independent opaque continuations; advancing one never
// moves the other.
type FulfillmentQuery struct {
	SlotID        int64
	Limit         int
	FileCursor    string
	HistoryCursor string
}

// FulfillmentFile is one committed file linked to the episode.
type FulfillmentFile struct {
	ID           string `json:"id"`
	EpisodeID    string `json:"episodeId"`
	Path         string `json:"path"`
	SizeBytes    string `json:"sizeBytes"`
	QualityState string `json:"qualityState" enum:"known,unknown,conflict"`
	QualityCode  string `json:"qualityCode,omitempty"`
}

// FulfillmentHistory is one committed history row linked to the episode.
type FulfillmentHistory struct {
	ID          string `json:"id"`
	EventTime   int64  `json:"eventTime"`
	IndexerName string `json:"indexerName,omitempty"`
	FilePath    string `json:"filePath"`
}

// Fulfillment is one same-snapshot episode fulfillment page. Files and
// History are never nil; a real zero size is the string "0".
type Fulfillment struct {
	TitleID            string               `json:"titleId"`
	SlotID             string               `json:"slotId"`
	EpisodeID          string               `json:"episodeId"`
	Season             int                  `json:"season"`
	Number             int                  `json:"number"`
	Desired            bool                 `json:"desired"`
	Available          bool                 `json:"available"`
	Remaining          bool                 `json:"remaining"`
	State              string               `json:"state"`
	Reason             string               `json:"reason,omitempty"`
	CollectionRevision int64                `json:"collectionRevision"`
	Files              []FulfillmentFile    `json:"files" nullable:"false"`
	History            []FulfillmentHistory `json:"history" nullable:"false"`
	TotalFiles         int64                `json:"totalFiles" minimum:"0"`
	TotalHistory       int64                `json:"totalHistory" minimum:"0"`
	FilesNextCursor    *string              `json:"filesNextCursor,omitempty"`
	HistoryNextCursor  *string              `json:"historyNextCursor,omitempty"`
}

type fulfillmentCursorBody struct {
	V         int    `json:"v"`
	Kind      string `json:"k"`
	TitleID   int64  `json:"t"`
	SlotID    int64  `json:"s"`
	EpisodeID int64  `json:"e"`
	Limit     int    `json:"n"`
	Revision  int64  `json:"r"`
	AfterID   int64  `json:"a"`
}

func encodeFulfillmentCursor(kind string, titleID, slotID, episodeID int64, limit int, revision, afterID int64) string {
	raw, _ := json.Marshal(fulfillmentCursorBody{
		V: 1, Kind: kind, TitleID: titleID, SlotID: slotID, EpisodeID: episodeID,
		Limit: limit, Revision: revision, AfterID: afterID,
	})
	return base64.RawURLEncoding.EncodeToString(raw)
}

func decodeFulfillmentCursor(raw, kind string, titleID, slotID, episodeID int64, limit int) (fulfillmentCursorBody, error) {
	if raw == "" {
		return fulfillmentCursorBody{}, nil
	}
	if len(raw) > fulfillmentMaxCursor {
		return fulfillmentCursorBody{}, ErrFulfillmentCursorInvalid
	}
	data, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return fulfillmentCursorBody{}, ErrFulfillmentCursorInvalid
	}
	decoder := json.NewDecoder(strings.NewReader(string(data)))
	decoder.DisallowUnknownFields()
	var cursor fulfillmentCursorBody
	if err := decoder.Decode(&cursor); err != nil {
		return fulfillmentCursorBody{}, ErrFulfillmentCursorInvalid
	}
	var extra struct{}
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		return fulfillmentCursorBody{}, ErrFulfillmentCursorInvalid
	}
	if cursor.V != 1 || cursor.AfterID < 0 || cursor.Revision < 0 {
		return fulfillmentCursorBody{}, ErrFulfillmentCursorInvalid
	}
	if cursor.Kind != kind || cursor.TitleID != titleID || cursor.SlotID != slotID ||
		cursor.EpisodeID != episodeID || cursor.Limit != limit {
		return fulfillmentCursorBody{}, ErrFulfillmentCursorStale
	}
	return cursor, nil
}

// EpisodeFulfillment reads one episode's committed fulfillment in one
// snapshot. The Wanted projection row, when present, supplies the state and
// revision; the slot_episode row is the fallback base fact.
func (l *Library) EpisodeFulfillment(ctx context.Context, titleID, episodeID int64, q FulfillmentQuery) (Fulfillment, error) {
	if titleID <= 0 || episodeID <= 0 || q.SlotID <= 0 {
		return Fulfillment{}, ErrFulfillmentInvalidQuery
	}
	limit := q.Limit
	if limit == 0 {
		limit = fulfillmentDefaultLimit
	}
	if limit < 1 || limit > fulfillmentMaxLimit {
		return Fulfillment{}, ErrFulfillmentInvalidQuery
	}
	fileCursor, err := decodeFulfillmentCursor(q.FileCursor, "file", titleID, q.SlotID, episodeID, limit)
	if err != nil {
		return Fulfillment{}, err
	}
	historyCursor, err := decodeFulfillmentCursor(q.HistoryCursor, "history", titleID, q.SlotID, episodeID, limit)
	if err != nil {
		return Fulfillment{}, err
	}
	var out Fulfillment
	err = l.db.Read(ctx, func(tx *sql.Tx) error {
		queries := storedb.New(tx)
		base, err := queries.GetEpisodeFulfillmentSlotEpisode(ctx, storedb.GetEpisodeFulfillmentSlotEpisodeParams{
			TitleID: titleID, SlotID: q.SlotID, EpisodeID: episodeID,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return ErrFulfillmentNotFound
		}
		if err != nil {
			return err
		}
		out = Fulfillment{
			TitleID:   strconv.FormatInt(titleID, 10),
			SlotID:    strconv.FormatInt(q.SlotID, 10),
			EpisodeID: strconv.FormatInt(episodeID, 10),
			Season:    int(base.Season),
			Number:    int(base.Number),
			Desired:   base.Monitored == 1,
			Files:     []FulfillmentFile{},
			History:   []FulfillmentHistory{},
		}
		out.Available = base.State == "on_disk"
		out.Remaining = out.Desired && !out.Available
		out.State = base.State
		out.CollectionRevision = 1

		wanted, werr := queries.GetEpisodeFulfillmentWanted(ctx, storedb.GetEpisodeFulfillmentWantedParams{
			TitleID: titleID, SlotID: q.SlotID, EpisodeID: episodeID,
		})
		if werr == nil {
			out.Desired = wanted.Desired == 1
			out.Available = wanted.Available == 1
			out.Remaining = wanted.Remaining == 1
			out.State = wanted.State
			out.Reason = wanted.ReasonText
			out.CollectionRevision = wanted.RowRevision
			if out.CollectionRevision < 1 {
				out.CollectionRevision = 1
			}
		} else if !errors.Is(werr, sql.ErrNoRows) {
			return werr
		}

		// A cursor minted against another snapshot revision never splices
		// this snapshot's collections.
		if fileCursor.Revision > 0 && fileCursor.Revision != out.CollectionRevision {
			return ErrFulfillmentCursorStale
		}
		if historyCursor.Revision > 0 && historyCursor.Revision != out.CollectionRevision {
			return ErrFulfillmentCursorStale
		}

		fileRows, err := queries.ListEpisodeFulfillmentFiles(ctx, storedb.ListEpisodeFulfillmentFilesParams{
			TitleID: titleID, SlotID: q.SlotID, EpisodeID: episodeID,
			ID: fileCursor.AfterID, Limit: int64(limit + 1),
		})
		if err != nil {
			return err
		}
		envelope := 0
		for _, row := range fileRows {
			envelope += len(row.RelativePath) + 64
			if envelope > fulfillmentMaxEnvelope {
				return ErrFulfillmentTooLarge
			}
		}
		for _, row := range fileRows {
			if len(out.Files) >= limit {
				break
			}
			out.Files = append(out.Files, FulfillmentFile{
				ID:           strconv.FormatInt(row.ID, 10),
				EpisodeID:    strconv.FormatInt(episodeID, 10),
				Path:         row.RelativePath,
				SizeBytes:    strconv.FormatInt(row.SizeBytes, 10),
				QualityState: "unknown",
			})
		}
		if len(fileRows) > limit && len(out.Files) > 0 {
			last := out.Files[len(out.Files)-1]
			lastID, _ := strconv.ParseInt(last.ID, 10, 64)
			cursor := encodeFulfillmentCursor("file", titleID, q.SlotID, episodeID, limit, out.CollectionRevision, lastID)
			out.FilesNextCursor = &cursor
		}
		out.TotalFiles, err = queries.CountEpisodeFulfillmentFiles(ctx, storedb.CountEpisodeFulfillmentFilesParams{
			TitleID: titleID, SlotID: q.SlotID, EpisodeID: episodeID,
		})
		if err != nil {
			return err
		}

		historyRows, err := queries.ListEpisodeFulfillmentHistory(ctx, storedb.ListEpisodeFulfillmentHistoryParams{
			TitleID: titleID, EpisodeID: episodeID, SlotID: q.SlotID,
			ID: historyCursor.AfterID, Limit: int64(limit + 1),
		})
		if err != nil {
			return err
		}
		for _, row := range historyRows {
			envelope += len(row.FilePath) + 64
			if envelope > fulfillmentMaxEnvelope {
				return ErrFulfillmentTooLarge
			}
		}
		for _, row := range historyRows {
			if len(out.History) >= limit {
				break
			}
			out.History = append(out.History, FulfillmentHistory{
				ID:          strconv.FormatInt(row.ID, 10),
				EventTime:   row.EventTime,
				IndexerName: row.IndexerName.String,
				FilePath:    row.FilePath,
			})
		}
		if len(historyRows) > limit && len(out.History) > 0 {
			last := out.History[len(out.History)-1]
			lastID, _ := strconv.ParseInt(last.ID, 10, 64)
			cursor := encodeFulfillmentCursor("history", titleID, q.SlotID, episodeID, limit, out.CollectionRevision, lastID)
			out.HistoryNextCursor = &cursor
		}
		out.TotalHistory, err = queries.CountEpisodeFulfillmentHistory(ctx, storedb.CountEpisodeFulfillmentHistoryParams{
			TitleID: titleID, EpisodeID: episodeID, SlotID: q.SlotID,
		})
		return err
	})
	if err != nil {
		return Fulfillment{}, err
	}
	if out.Files == nil {
		out.Files = []FulfillmentFile{}
	}
	if out.History == nil {
		out.History = []FulfillmentHistory{}
	}
	return out, nil
}
