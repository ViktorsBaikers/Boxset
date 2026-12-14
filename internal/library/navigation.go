package library

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"unicode"
	"unicode/utf8"

	"github.com/ViktorsBaikers/Boxset/internal/store"
)

// Filtered random access: anchors and a window over the same normalized
// BrowseQuery. One call lands on the target window; the read snapshot owns
// the rows, the total and the collection revision together, so a stale
// expected revision is refused instead of mixing a stale rank with a new
// total. Letter lookup classifies the actual first rune of each name in
// current order; it never strips a binary prefix from a collation key.

// Anchor is one sampled position of a filtered order: its rank, the stable
// title there, and a seek token. The token is the Browse cursor of the row
// before the anchor (empty for rank zero), so a page read with it as the
// continuation starts exactly at the anchor row.
type Anchor struct {
	Rank    int64   `json:"rank"`
	TitleID TitleID `json:"titleId"`
	Seek    string  `json:"seek"`
}

// AnchorPage is the bounded anchor set of one filtered order. Anchors holds
// at most 500 entries and the whole page encodes below 32 KiB; when a seek
// token cannot fit the compact bound the anchor is omitted and the caller
// uses bounded rank mode instead.
type AnchorPage struct {
	Anchors            []Anchor `json:"anchors"`
	Total              int64    `json:"total"`
	CollectionRevision int64    `json:"collectionRevision"`
	QueryFingerprint   string   `json:"queryFingerprint"`
	ResolvedLanguage   string   `json:"resolvedLanguage"`
}

const (
	maxAnchors       = 500
	maxAnchorBytes   = 32 << 10
	maxSeekToken     = 256
	anchorPageTarget = maxAnchorBytes
)

// WindowMode names the one target a WindowQuery carries.
type WindowMode string

const (
	WindowByID     WindowMode = "id"
	WindowByRank   WindowMode = "rank"
	WindowByLetter WindowMode = "letter"
)

// WindowQuery is one filtered window request: the BrowseQuery without a
// cursor, the collection revision the caller computed its target from, and
// exactly one of a stable title id, a rank, or a letter.
type WindowQuery struct {
	Query                      BrowseQuery
	ExpectedCollectionRevision int64
	Mode                       WindowMode
	TitleID                    TitleID
	Rank                       int64
	Letter                     string
}

// WindowPage is the landed window plus where it landed. TargetStatus is
// "found" when the target row heads the page and "absent" when it is not in
// the current filtered order; an absent target returns the first page so the
// caller refreshes honestly instead of showing a stale window.
type WindowPage struct {
	Page         BrowsePage
	StartRank    int64
	TargetStatus string
	TargetID     TitleID
}

type orderedRow struct {
	id          TitleID
	name        string
	nameMissing int64
	ascKey      []byte
	descKey     []byte
	sv1, sv2    any
}

// scanOrdered walks the filtered order once, in Browse order, invoking visit
// per row until it returns false. It binds the exact page statement the
// Browse read uses, with the limit raised to the filtered total.
// shortcut: one ordered pass resolves id/letter targets; upgrade to
// key-count seeks when catalogue sizes outgrow a single scan.
func scanOrdered(ctx context.Context, tx *sql.Tx, q browseQuery, total int64, visit func(rank int64, row orderedRow) (bool, error)) error {
	var query string
	var args []any
	if q.term != "" {
		var err error
		query, args, err = browseSearchPageSQL(q, browseCursor{}, nil, false)
		if err != nil {
			return err
		}
		args[len(args)-1] = total
	} else {
		args = append(q.baseArgs(), total)
		query = browsePageSQL(q, false)
	}
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	var rank int64
	for rows.Next() {
		var row orderedRow
		var metadataID, name sql.NullString
		var kind, reason, profile, mediaState, spine string
		var revision, slotID, monitored, size, full, omitted int64
		if err := rows.Scan(&row.id, &metadataID, &kind, &name, &reason, &revision,
			&slotID, &profile, &monitored, &mediaState, &size,
			&spine, &full, &omitted, &row.ascKey, &row.descKey, &row.nameMissing, &row.sv1, &row.sv2); err != nil {
			return err
		}
		row.ascKey = append([]byte(nil), row.ascKey...)
		row.descKey = append([]byte(nil), row.descKey...)
		if name.Valid {
			row.name = name.String
		}
		goOn, err := visit(rank, row)
		if err != nil {
			return err
		}
		rank++
		if !goOn {
			break
		}
	}
	return rows.Err()
}

// afterCursor builds the keyset continuation that starts strictly after row,
// in the shape browseRows consumes.
func (row orderedRow) afterCursor(q browseQuery) (browseCursor, []byte) {
	after := browseCursor{ID: int64(row.id)}
	if q.sortSpecOf().kind == "title" {
		after.Missing = int(row.nameMissing)
		return after, browseCursorKey(q, row.ascKey, row.descKey)
	}
	key, isNull := sortValueString(row.sv1)
	if q.sortSpecOf().kind == "status" && !isNull {
		second, _ := sortValueString(row.sv2)
		key += ":" + second
	}
	after.Missing = b2i(isNull)
	return after, []byte(key)
}

func (row orderedRow) seekCursor(q browseQuery, fingerprint string, installID string, epoch, revision int64) *BrowseCursor {
	after, key := row.afterCursor(q)
	return encodeBrowseCursor(browseCursor{
		V: browseContract, Projection: browseProjectionVersion, Query: fingerprint,
		InstallID: installID, RestoreEpoch: epoch, SchemaVersion: store.SchemaVersion,
		CollectionRevision: revision,
		Key:                base64.RawURLEncoding.EncodeToString(key),
		ID:                 after.ID, Missing: after.Missing,
	})
}

func browseTotal(ctx context.Context, tx *sql.Tx, q browseQuery) (int64, error) {
	var total int64
	if q.term == "" {
		if err := tx.QueryRowContext(ctx, qBrowseTotal+q.filter.where, q.baseArgs()...).Scan(&total); err != nil {
			return 0, err
		}
		return total, nil
	}
	from, args := browseFromSearch(q)
	if err := tx.QueryRowContext(ctx, `SELECT count(*)`+from, args...).Scan(&total); err != nil {
		return 0, err
	}
	return total, nil
}

// letterMatches reports whether name starts, in the caller's letter class,
// with the target letter: A-Z match the uppercased first rune, and "#"
// matches a name whose first rune is not a letter. Unavailable names have
// no initial and never match.
func letterMatches(name string, letter string) bool {
	if name == "" {
		return false
	}
	r, _ := utf8.DecodeRuneInString(name)
	if letter == "#" {
		return !unicode.IsLetter(r)
	}
	target, _ := utf8.DecodeRuneInString(letter)
	return unicode.ToUpper(r) == target
}

func validLetter(letter string) bool {
	if utf8.RuneCountInString(letter) != 1 {
		return false
	}
	r, _ := utf8.DecodeRuneInString(letter)
	return r == '#' || (r >= 'A' && r <= 'Z')
}

// Anchors returns at most 500 evenly spaced positions of the filtered order
// in one snapshot, sized to encode below 32 KiB. An anchor whose seek token
// exceeds the compact bound is omitted; the caller falls back to rank mode.
func (l *Library) Anchors(ctx context.Context, in BrowseQuery) (AnchorPage, error) {
	ctx, cancel := context.WithTimeout(ctx, listDeadline)
	defer cancel()
	if in.After != nil {
		return AnchorPage{}, invalid("cursor", "anchors carry no cursor")
	}
	q, err := in.normalize()
	if err != nil {
		return AnchorPage{}, err
	}
	fingerprint := q.fingerprint()
	var page AnchorPage
	err = l.db.Read(ctx, func(tx *sql.Tx) error {
		var installID string
		var epoch, revision int64
		if err := tx.QueryRowContext(ctx, `SELECT install_id, restore_epoch FROM installation WHERE id = 1`).Scan(&installID, &epoch); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM collection_revision WHERE name = 'media-list'`).Scan(&revision); err != nil {
			return err
		}
		total, err := browseTotal(ctx, tx, q)
		if err != nil {
			return err
		}
		page = AnchorPage{
			Anchors: []Anchor{}, Total: total, CollectionRevision: revision,
			QueryFingerprint: fingerprint, ResolvedLanguage: q.language,
		}
		if total == 0 {
			return nil
		}
		stride := (total + maxAnchors - 1) / maxAnchors
		var prev orderedRow
		return scanOrdered(ctx, tx, q, total, func(rank int64, row orderedRow) (bool, error) {
			if rank%stride == 0 {
				anchor := Anchor{Rank: rank, TitleID: row.id}
				if rank > 0 {
					anchor.Seek = prev.seekCursor(q, fingerprint, installID, epoch, revision).Token()
				}
				if len(anchor.Seek) <= maxSeekToken {
					page.Anchors = append(page.Anchors, anchor)
				}
			}
			prev = row
			return true, nil
		})
	})
	if err != nil {
		return AnchorPage{}, err
	}
	if encoded, err := json.Marshal(page); err == nil && len(encoded) >= anchorPageTarget {
		page.Anchors = []Anchor{}
	}
	return page, nil
}

// Window lands one filtered page at a stable id, a rank, or a letter in a
// single snapshot. The expected collection revision must equal the current
// one; a mismatch is stale, never a stale rank read against a new total.
func (l *Library) Window(ctx context.Context, in WindowQuery) (WindowPage, error) {
	ctx, cancel := context.WithTimeout(ctx, listDeadline)
	defer cancel()
	if in.Query.After != nil {
		return WindowPage{}, invalid("cursor", "window carries no cursor")
	}
	if in.ExpectedCollectionRevision < 0 {
		return WindowPage{}, invalid("expectedCollectionRevision", "must not be negative")
	}
	q, err := in.Query.normalize()
	if err != nil {
		return WindowPage{}, err
	}
	switch in.Mode {
	case WindowByID:
		if in.TitleID < 1 {
			return WindowPage{}, invalid("titleId", "must be a canonical title id")
		}
	case WindowByRank:
		if in.Rank < 0 {
			return WindowPage{}, invalid("rank", "must not be negative")
		}
	case WindowByLetter:
		if q.sort != browseSortTitle {
			return WindowPage{}, invalid("letter", "letter jumps require title sort")
		}
		if !validLetter(in.Letter) {
			return WindowPage{}, invalid("letter", "must be one letter A-Z or #")
		}
	default:
		return WindowPage{}, invalid("mode", "must be id, rank or letter")
	}
	fingerprint := q.fingerprint()
	var out WindowPage
	err = l.db.Read(ctx, func(tx *sql.Tx) error {
		var installID string
		var epoch, revision int64
		if err := tx.QueryRowContext(ctx, `SELECT install_id, restore_epoch FROM installation WHERE id = 1`).Scan(&installID, &epoch); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT revision FROM collection_revision WHERE name = 'media-list'`).Scan(&revision); err != nil {
			return err
		}
		if in.ExpectedCollectionRevision != revision {
			return ListCursorStale{Reason: "collection_revision"}
		}
		total, err := browseTotal(ctx, tx, q)
		if err != nil {
			return err
		}
		foundRank := int64(-1)
		var target orderedRow
		var pred orderedRow
		hasPred := false
		if total > 0 {
			var prev orderedRow
			err = scanOrdered(ctx, tx, q, total, func(rank int64, row orderedRow) (bool, error) {
				hit := false
				switch in.Mode {
				case WindowByID:
					hit = row.id == in.TitleID
				case WindowByRank:
					hit = rank == in.Rank
				case WindowByLetter:
					hit = letterMatches(row.name, in.Letter)
				}
				if hit {
					foundRank = rank
					target = row
					pred = prev
					hasPred = rank > 0
					return false, nil
				}
				prev = row
				return true, nil
			})
			if err != nil {
				return err
			}
		}
		var after browseCursor
		var afterKey []byte
		paging := false
		out.TargetStatus = "absent"
		out.StartRank = 0
		if foundRank >= 0 {
			out.TargetStatus = "found"
			out.StartRank = foundRank
			out.TargetID = target.id
			if hasPred {
				after, afterKey = pred.afterCursor(q)
				paging = true
			}
		}
		items, keys, nulls, more, err := browseRows(ctx, tx, q, after, afterKey, paging)
		if err != nil {
			return err
		}
		out.Page = BrowsePage{
			Items: items, Total: total, CollectionRevision: revision,
			ProjectionVersion: browseProjectionVersion, QueryFingerprint: fingerprint,
			ResolvedLanguage: q.language,
		}
		if more && len(items) > 0 {
			last := len(items) - 1
			missing := b2i(items[last].NameUnavailable)
			if q.sortSpecOf().kind != "title" {
				missing = b2i(nulls[last])
			}
			out.Page.Next = encodeBrowseCursor(browseCursor{
				V: browseContract, Projection: browseProjectionVersion, Query: fingerprint,
				InstallID: installID, RestoreEpoch: epoch, SchemaVersion: store.SchemaVersion,
				CollectionRevision: revision,
				Key:                base64.RawURLEncoding.EncodeToString(keys[last]),
				ID:                 int64(items[last].ID), Missing: missing,
			})
		}
		return nil
	})
	if err != nil {
		return WindowPage{}, err
	}
	return out, nil
}
