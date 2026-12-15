package logs

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/redact"
)

// The retained-record read bounds (architecture § Events contract, shared
// with the stream every live frame rides): one entry's JSON is one frame
// payload, so its fields are capped far under the 8192-byte frame bound and
// a page is a bounded latest window, never the whole ring.
const (
	// DefaultPageLimit is the page size when a filter asks for none.
	DefaultPageLimit = 100
	// MaxPageLimit is the most entries one page ever carries.
	MaxPageLimit = 256
	// maxMessageRunes and maxAttrRunes cap one entry's text; maxAttrs caps
	// its attributes. Together they keep one marshalled entry inside the
	// 8192-byte frame payload bound with room to spare.
	maxMessageRunes = 1024
	maxAttrRunes    = 256
	maxAttrs        = 16
)

// Entry is one retained record projected to what a log viewer may see: its
// sequence in the handler's boot, time, level, an already-redacted message
// and scalar attributes. Credential-named attributes are omitted whole and
// non-scalar values never appear, so nothing here can carry a secret a
// redactor upstream missed.
type Entry struct {
	Seq     int64             `json:"seq"`
	Time    time.Time         `json:"time"`
	Level   string            `json:"level"`
	Message string            `json:"message"`
	Attrs   map[string]string `json:"attrs,omitempty"`
}

// Filter is the server-side page filter: a level floor, a search text and
// the bounded page size. Empty means that dimension does not filter.
type Filter struct {
	MinLevel string
	Query    string
	Limit    int
}

// Page is one bounded read of the retained records. Boot names the handler
// instance that produced them, Watermark is the last sequence it appended,
// and Gap reports a retained record that could not be projected: the page
// is then partial and says so, never silently complete.
type Page struct {
	Boot      string  `json:"boot"`
	Watermark int64   `json:"watermark"`
	Gap       bool    `json:"gap"`
	Entries   []Entry `json:"entries"`
}

// Read projects the ring's retained records through f, oldest first within
// the latest bounded window. The ring drops oldest first, so the retained
// window's first sequence is the appended count less what it still holds.
func (h *RingHandler) Read(f Filter) Page {
	raws := h.ring.Entries()
	total := h.st.seq.Load()
	first := total - int64(len(raws)) + 1
	if first < 1 {
		first = 1
	}
	page := Page{Boot: h.st.boot, Watermark: total}
	matched := make([]Entry, 0, min(len(raws), MaxPageLimit))
	for i, raw := range raws {
		entry, ok := parseEntry(raw, first+int64(i))
		if !ok {
			page.Gap = true
			continue
		}
		if !f.matches(entry) {
			continue
		}
		matched = append(matched, entry)
	}
	limit := f.Limit
	if limit <= 0 {
		limit = DefaultPageLimit
	}
	if limit > MaxPageLimit {
		limit = MaxPageLimit
	}
	if len(matched) > limit {
		matched = matched[len(matched)-limit:]
	}
	page.Entries = matched
	return page
}

func (f Filter) matches(e Entry) bool {
	if levelRank(e.Level) < levelRank(f.MinLevel) {
		return false
	}
	if f.Query == "" {
		return true
	}
	q := strings.ToLower(f.Query)
	if strings.Contains(strings.ToLower(e.Message), q) {
		return true
	}
	for _, v := range e.Attrs {
		if strings.Contains(strings.ToLower(v), q) {
			return true
		}
	}
	return false
}

func levelRank(level string) int {
	switch strings.ToLower(level) {
	case "debug":
		return 0
	case "info":
		return 1
	case "warn":
		return 2
	case "error":
		return 3
	default:
		return 1
	}
}

func levelName(level slog.Level) string {
	switch {
	case level < slog.LevelInfo:
		return "debug"
	case level < slog.LevelWarn:
		return "info"
	case level < slog.LevelError:
		return "warn"
	default:
		return "error"
	}
}

// capRunes truncates s to at most n runes.
func capRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[:n])
}

// entryFromRecord projects one record to its safe entry. The redactor wraps
// the ring in the serve chain, so values arrive redacted; String runs again
// here so a ring used without one still cannot retain a credential verbatim.
func entryFromRecord(seq int64, r slog.Record) Entry {
	entry := Entry{
		Seq:     seq,
		Time:    r.Time.UTC(),
		Level:   levelName(r.Level),
		Message: capRunes(redact.String(r.Message), maxMessageRunes),
	}
	r.Attrs(func(a slog.Attr) bool {
		if len(entry.Attrs) >= maxAttrs {
			return false
		}
		if redact.SecretKey(a.Key) {
			return true
		}
		if text, ok := scalarText(a.Value.Resolve()); ok {
			if entry.Attrs == nil {
				entry.Attrs = map[string]string{}
			}
			entry.Attrs[a.Key] = capRunes(redact.String(text), maxAttrRunes)
		}
		return true
	})
	return entry
}

func scalarText(v slog.Value) (string, bool) {
	switch v.Kind() {
	case slog.KindString:
		return v.String(), true
	case slog.KindInt64:
		return strconv.FormatInt(v.Int64(), 10), true
	case slog.KindUint64:
		return strconv.FormatUint(v.Uint64(), 10), true
	case slog.KindFloat64:
		return strconv.FormatFloat(v.Float64(), 'g', -1, 64), true
	case slog.KindBool:
		return strconv.FormatBool(v.Bool()), true
	case slog.KindTime:
		return v.Time().UTC().Format(time.RFC3339Nano), true
	case slog.KindDuration:
		return v.Duration().String(), true
	default:
		return "", false
	}
}

// parseEntry projects one retained JSON record. Anything that is not a
// whole JSON object with a time, a level and a message is refused: the
// caller reports it as a gap rather than guessing at a truncated record.
func parseEntry(raw []byte, seq int64) (Entry, bool) {
	var head struct {
		Time    string `json:"time"`
		Level   string `json:"level"`
		Message string `json:"msg"`
	}
	if err := json.Unmarshal(raw, &head); err != nil || head.Time == "" || head.Level == "" {
		return Entry{}, false
	}
	when, err := time.Parse(time.RFC3339Nano, head.Time)
	if err != nil {
		return Entry{}, false
	}
	var attrs map[string]any
	if err := json.Unmarshal(raw, &attrs); err != nil {
		return Entry{}, false
	}
	entry := Entry{
		Seq:     seq,
		Time:    when.UTC(),
		Level:   levelName(levelValue(head.Level)),
		Message: capRunes(redact.String(head.Message), maxMessageRunes),
	}
	for key, value := range attrs {
		switch key {
		case "time", "level", "msg", "source":
			continue
		}
		if len(entry.Attrs) >= maxAttrs || redact.SecretKey(key) {
			continue
		}
		var text string
		switch v := value.(type) {
		case string:
			text = v
		case float64, bool:
			text = fmt.Sprint(v)
		case nil:
			continue
		default:
			continue
		}
		if entry.Attrs == nil {
			entry.Attrs = map[string]string{}
		}
		entry.Attrs[key] = capRunes(redact.String(text), maxAttrRunes)
	}
	return entry, true
}

func levelValue(name string) slog.Level {
	switch strings.ToUpper(name) {
	case "DEBUG":
		return slog.LevelDebug
	case "WARN":
		return slog.LevelWarn
	case "ERROR":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
