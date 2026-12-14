package notify

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/child"
)

// Script destination: one compatible event runs one configured script
// under the shared child guardian. The wire is exactly the allowlisted
// names built here plus minimal PATH/TZ/locale; nothing is inherited
// from the parent process. A run counts as delivered only when the
// guardian returns matching TreeQuiescent evidence for the whole
// managed tree and the leader exited 0 in time. Leader exit, a lost
// acknowledgement, or any uncertain observation is unknown, never
// success, so the delivery dispatcher fences it against replay.
//
// The recorded legacy wire is not yet qualified (F50 in the M10
// evidence), so no legacy names are fabricated here: the wire below is
// Boxset-qualified and allowlisted, and qualifying the legacy mapping
// later is a data change behind WireEnv, not a new execution path.
//
// The child runner accepts no event environment (its guardian passes
// only its marker), so the wire reaches the script through
// `env -i` as the guardian's leader: env replaces itself with the
// script, keeping the script inside the managed tree. When no env
// binary exists the run is unknown, never a silent success.
const (
	// MaxScriptOutputBytes caps retained script output. It mirrors the
	// child's transcript cap: output is drained uncapped by the
	// guardian, retained to this many bytes, redacted, then returned.
	MaxScriptOutputBytes = child.Cap

	// DefaultScriptPATH is the minimal PATH a script receives. It is a
	// fixed list, never the parent process's PATH.
	DefaultScriptPATH = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	// DefaultScriptTZ is the TZ a script receives unless configured.
	DefaultScriptTZ = "UTC"
	// DefaultScriptLang is the locale a script receives unless configured.
	DefaultScriptLang = "C.UTF-8"
)

// scriptEnvCandidates are the env binaries tried, in order, as the
// guardian's leader. The first existing regular file wins.
var scriptEnvCandidates = []string{"/usr/bin/env", "/bin/env"}

// ScriptConfig is one configured script destination. Path must be
// absolute so the script cannot be resolved through the wire PATH.
// Timeout bounds the whole managed tree; the guardian kills the
// process group when it expires.
type ScriptConfig struct {
	Path    string
	Args    []string
	Dir     string
	Timeout time.Duration
	PATH    string
	TZ      string
	Lang    string
}

// ScriptResult is the evidenced outcome of one script run. Outcome is
// one of OutcomeDelivered, OutcomeFailed or OutcomeUnknown. Delivered
// requires quiescent tree evidence; anything uncertain is Unknown.
// Reason is a structured token (P-10); output carries no secret bytes
// because the guardian redacts before anyone reads it.
type ScriptResult struct {
	Outcome    string
	Reason     string
	Exit       int
	TimedOut   bool
	Output     string
	Completion string
}

func (c ScriptConfig) normalized() (ScriptConfig, bool) {
	out := c
	if out.PATH == "" {
		out.PATH = DefaultScriptPATH
	}
	if out.TZ == "" {
		out.TZ = DefaultScriptTZ
	}
	if out.Lang == "" {
		out.Lang = DefaultScriptLang
	}
	if out.Path == "" || len(out.Path) > 4096 || !filepath.IsAbs(out.Path) ||
		len(out.Dir) > 4096 || (out.Dir != "" && !filepath.IsAbs(out.Dir)) ||
		out.Timeout <= 0 || len(out.Args) > 128 ||
		!cleanValue(out.Path) || !cleanValue(out.Dir) ||
		!cleanValue(out.PATH) || len(out.PATH) > 4096 ||
		!validTZ(out.TZ) || !validLang(out.Lang) {
		return ScriptConfig{}, false
	}
	for _, arg := range out.Args {
		if len(arg) > 4096 || !cleanValue(arg) {
			return ScriptConfig{}, false
		}
	}
	return out, true
}

// cleanValue rejects bytes that would corrupt one environment entry.
func cleanValue(value string) bool {
	return !strings.ContainsAny(value, "\x00\r\n")
}

func validTZ(tz string) bool {
	if tz == "" || len(tz) > 64 || tz[0] == '-' || tz[0] == '/' {
		return false
	}
	for _, r := range tz {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '_' || r == '/' || r == '+' || r == '-' || r == '.':
		default:
			return false
		}
	}
	return true
}

func validLang(lang string) bool {
	if lang == "" || len(lang) > 64 {
		return false
	}
	for _, r := range lang {
		switch {
		case r >= 'A' && r <= 'Z', r >= 'a' && r <= 'z', r >= '0' && r <= '9':
		case r == '_' || r == '@' || r == '.' || r == '-':
		default:
			return false
		}
	}
	return true
}

// ScriptWireNames is every environment name a script may receive:
// the allowlisted event wire plus minimal PATH/TZ/locale. Nothing
// outside this list ever reaches a script.
var ScriptWireNames = []string{
	"BOXSET_COMPLETED", "BOXSET_DESTINATION_ID", "BOXSET_DESTINATION_KIND",
	"BOXSET_EVENT_KIND", "BOXSET_EVENT_TYPE", "BOXSET_IDENTITIES",
	"BOXSET_REMAINING", "BOXSET_SELECTED", "BOXSET_SEASON",
	"BOXSET_SKIPPED", "BOXSET_TITLE", "BOXSET_TITLE_ID",
	"BOXSET_WANTED_VERSION",
	"LANG", "LC_ALL", "PATH", "TZ",
}

// WireEnv builds the exact sorted environment for one script intent:
// allowlisted event fields only, genuinely absent dimensions omitted
// (never invented), plus minimal PATH/TZ/locale from the config. A
// value that cannot be carried safely refuses the whole wire; no
// partial environment is ever produced.
func WireEnv(cfg ScriptConfig, intent Intent) ([]string, error) {
	cfg, ok := cfg.normalized()
	if !ok {
		return nil, errInvalid("script_config_invalid")
	}
	return wireEnv(cfg, intent)
}

func wireEnv(cfg ScriptConfig, intent Intent) ([]string, error) {
	if err := intent.validate(); err != nil {
		return nil, err
	}
	m := intent.Message
	if m.Destination.Kind != "script" {
		return nil, errInvalid("script_wire_invalid")
	}
	pairs := map[string]string{
		"BOXSET_EVENT_KIND":       m.Kind,
		"BOXSET_EVENT_TYPE":       m.EventKind,
		"BOXSET_DESTINATION_ID":   strconv.FormatInt(m.Destination.ID, 10),
		"BOXSET_DESTINATION_KIND": m.Destination.Kind,
		"BOXSET_SELECTED":         strconv.Itoa(m.Selected),
		"BOXSET_COMPLETED":        strconv.Itoa(m.Completed),
		"BOXSET_SKIPPED":          strconv.Itoa(m.Skipped),
		"BOXSET_REMAINING":        strconv.Itoa(m.Remaining),
		"PATH":                    cfg.PATH,
		"TZ":                      cfg.TZ,
		"LANG":                    cfg.Lang,
		"LC_ALL":                  cfg.Lang,
	}
	if m.TitleKnown {
		pairs["BOXSET_TITLE_ID"] = strconv.FormatInt(m.TitleID, 10)
	}
	if m.SubjectKnown {
		pairs["BOXSET_TITLE"] = m.Subject
	}
	if m.SeasonPresent {
		pairs["BOXSET_SEASON"] = strconv.Itoa(m.Season)
	}
	if m.WantedPresent {
		pairs["BOXSET_WANTED_VERSION"] = m.WantedVersion
	}
	for _, identity := range m.Identities {
		if identity == "" || len(identity) > 4096 || strings.ContainsAny(identity, ",\x00\r\n") {
			return nil, errInvalid("script_wire_invalid")
		}
	}
	pairs["BOXSET_IDENTITIES"] = strings.Join(m.Identities, ",")
	for _, value := range pairs {
		if !cleanValue(value) || len(value) > 4096 {
			return nil, errInvalid("script_wire_invalid")
		}
	}
	names := make([]string, 0, len(pairs))
	for name := range pairs {
		names = append(names, name)
	}
	sort.Strings(names)
	env := make([]string, 0, len(names))
	for _, name := range names {
		env = append(env, name+"="+pairs[name])
	}
	return env, nil
}

// scriptAttemptID derives the guardian attempt binding from the intent
// identity and attempt number, so a replayed attempt can never claim
// another attempt's completion evidence.
func scriptAttemptID(intent Intent, attempt int) child.AttemptID {
	sum := sha256.Sum256([]byte(intent.Identity + "\x00" + strconv.Itoa(attempt)))
	var id child.AttemptID
	copy(id[:], sum[:len(id)])
	if id == (child.AttemptID{}) {
		id[0] = 1
	}
	return id
}

func scriptEnvBinary() (string, bool) {
	for _, candidate := range scriptEnvCandidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, true
		}
	}
	return "", false
}

// RunScript executes one script intent to evidenced completion. It
// spawns nothing when config or wire validation refuses: that is a
// definite failure (OutcomeFailed), not an uncertain effect. Every
// other non-success — leader exit with a surviving descendant,
// timeout without quiescence, platform containment unavailable, a
// crashed guardian — resolves to OutcomeUnknown.
func RunScript(ctx context.Context, cfg ScriptConfig, intent Intent, attempt int) ScriptResult {
	cfg, ok := cfg.normalized()
	if !ok {
		return ScriptResult{Outcome: OutcomeFailed, Reason: "script_config_invalid", Exit: -1}
	}
	env, err := wireEnv(cfg, intent)
	if err != nil {
		return ScriptResult{Outcome: OutcomeFailed, Reason: "script_wire_invalid", Exit: -1}
	}
	binary, found := scriptEnvBinary()
	if !found {
		return ScriptResult{Outcome: OutcomeUnknown, Reason: "script_env_unavailable", Exit: -1}
	}
	attemptID := scriptAttemptID(intent, attempt)
	args := make([]string, 0, len(env)+len(cfg.Args)+3)
	args = append(args, "-i", "--")
	args = append(args, env...)
	args = append(args, cfg.Path)
	args = append(args, cfg.Args...)
	result, _ := child.Run(ctx, child.Spec{
		Path:      binary,
		Args:      args,
		Dir:       cfg.Dir,
		Timeout:   cfg.Timeout,
		AttemptID: attemptID,
	})
	out := ScriptResult{
		Exit:       result.Exit,
		TimedOut:   result.TimedOut,
		Output:     result.Output,
		Completion: string(result.Completion.State),
	}
	if len(out.Output) > MaxScriptOutputBytes {
		out.Output = out.Output[:MaxScriptOutputBytes]
	}
	// Only matching tree quiescence is containment evidence. An exit
	// code, however clean, without it proves nothing about descendants.
	if result.Completion.AttemptID != attemptID || result.Completion.State != child.TreeQuiescent {
		out.Outcome, out.Reason = OutcomeUnknown, "script_containment_unknown"
		return out
	}
	switch {
	case result.TimedOut:
		out.Outcome, out.Reason = OutcomeFailed, "script_timeout"
	case result.Exit == 0:
		out.Outcome, out.Reason = OutcomeDelivered, "script_completed"
	default:
		out.Outcome, out.Reason = OutcomeFailed, "script_exit_nonzero"
	}
	return out
}

// ScriptSender adapts RunScript to the delivery Sender seam: one
// attempt, one evidenced outcome, no second retry path. Unknown
// outcomes fence the intent in the dispatcher exactly like any other
// destination's uncertain effect.
type ScriptSender struct {
	cfg ScriptConfig
}

// NewScriptSender builds a Sender for one script configuration.
func NewScriptSender(cfg ScriptConfig) *ScriptSender { return &ScriptSender{cfg: cfg} }

// Send runs the script for one intent attempt.
func (s *ScriptSender) Send(ctx context.Context, intent Intent, attempt int) (string, error) {
	return RunScript(ctx, s.cfg, intent, attempt).Outcome, nil
}
