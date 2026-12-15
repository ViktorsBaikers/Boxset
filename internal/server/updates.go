package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// updateFetcher resolves one channel's published version. A nil fetcher on
// the backend builds the shared-outbound fetcher; tests inject a recording
// fake so no live provider is ever called.
type updateFetcher func(ctx context.Context, channel string) (version, sourceRevision string, err error)

var (
	errUpdateFetchInvalid     = errors.New("update response invalid")
	errUpdateFetchTimeout     = errors.New("update fetch timeout")
	errUpdateNoSource         = errors.New("update source unavailable")
	errUpdateFetchUnavailable = errors.New("update fetch unavailable")
)

const updateChannelStable = "stable"
const updateChannelEdge = "edge"
const updateOperationCheck = "update_check"

// defaultStableUpdateURL is the qualified stable metadata source. Edge has
// no qualified producer yet, so an unconfigured edge channel stays honestly
// unavailable instead of borrowing the stable endpoint.
const defaultStableUpdateURL = "https://api.github.com/repos/ViktorsBaikers/Boxset/releases/latest"

func updateSourceFor(channel string) string {
	if channel == updateChannelEdge {
		return "main_image"
	}
	return "github_releases"
}

func parseDecimalRevision(s string) (int64, bool) {
	if s == "" || len(s) > 19 {
		return 0, false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	if len(s) > 1 && s[0] == '0' {
		return 0, false
	}
	v, err := strconv.ParseInt(s, 10, 64)
	return v, err == nil && v >= 1
}

// privateReadEligible is the C02 private-read predicate over the confirmed
// principal: a current Admin cookie or admin key, or an Admin read-scope
// key (users:read without library:manage). Ordinary-write and
// indexer-admin keys, Members, Viewers and the local bypass never qualify.
func privateReadEligible(actor auth.Actor, p auth.Principal) bool {
	cred := actor.Credential()
	if cred == auth.CredentialLocalBypass || cred == "" {
		return false
	}
	if !p.Has(auth.RightStatusRead) {
		return false
	}
	if p.Has(auth.RightAccountsManage) {
		return true
	}
	return cred == "key" && p.Has(auth.RightUsersRead) && !p.Has(auth.RightLibraryManage)
}

func (s *Server) updateBackend() (*Backend, error) {
	b := s.backend.Load()
	if b == nil || b.DB == nil {
		return nil, api.ErrUpdateNoService
	}
	return b, nil
}

// ReadUpdate is the getUpdate service: current private authority first, then
// the durable channel row. A missing schema or row is an honest
// unavailable/unchecked state, never a fabricated current version.
func (s *Server) ReadUpdate(ctx context.Context, channel string) (api.UpdateStatus, error) {
	if channel != updateChannelStable && channel != updateChannelEdge {
		return api.UpdateStatus{}, api.ErrUpdateInvalid
	}
	b, err := s.updateBackend()
	if err != nil {
		return api.UpdateStatus{}, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.UpdateStatus{}, api.ErrUpdateForbidden
	}
	var st api.UpdateStatus
	readErr := b.DB.Read(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		p, err := actor.Recheck(ctx, q, auth.RightStatusRead, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !privateReadEligible(actor, p) {
			return api.ErrUpdateForbidden
		}
		inst, err := q.GetInstallation(ctx)
		if err != nil {
			return err
		}
		cfg, err := q.GetCurrentAuthConfiguration(ctx)
		if err != nil {
			return err
		}
		st = api.UpdateStatus{
			InstallationID:     inst.InstallID,
			RestoreEpoch:       strconv.FormatInt(inst.RestoreEpoch, 10),
			PermissionRevision: strconv.FormatInt(cfg.PermissionRevision, 10),
			Revision:           "1",
			CurrentVersion:     b.Version,
			Channel:            channel,
			State:              "unchecked",
			Source:             updateSourceFor(channel),
		}
		row, err := q.GetOpsUpdate(ctx, channel)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			return nil
		case err != nil:
			st.State = "unavailable"
			st.ReasonCode = "update_schema_unavailable"
			return nil
		}
		st = mapOpsUpdate(row, st)
		return nil
	})
	if readErr != nil {
		if errors.Is(readErr, auth.ErrForbidden) || errors.Is(readErr, api.ErrUpdateForbidden) {
			return api.UpdateStatus{}, api.ErrUpdateForbidden
		}
		if errors.Is(readErr, auth.ErrSessionInvalid) {
			return api.UpdateStatus{}, api.ErrUpdateForbidden
		}
		return api.UpdateStatus{}, readErr
	}
	return st, nil
}

func mapOpsUpdate(row storedb.OpsUpdate, base api.UpdateStatus) api.UpdateStatus {
	st := base
	// The running binary's version always wins over the durable row's: a
	// row seeded or checked by an older binary must never display as the
	// current version.
	st.Revision = strconv.FormatInt(row.Revision, 10)
	st.Channel = row.Channel
	st.State = row.State
	st.Source = row.Source
	if row.AvailableVersion.Valid {
		st.AvailableVersion = row.AvailableVersion.String
	}
	if row.CheckedAt.Valid {
		t := time.Unix(row.CheckedAt.Int64, 0).UTC()
		st.CheckedAt = &t
	}
	if row.SourceRevision.Valid {
		st.SourceRevision = row.SourceRevision.String
	}
	if row.ReasonCode.Valid {
		st.ReasonCode = row.ReasonCode.String
	}
	return st
}

// CheckUpdate runs one attributed check: a durable accepted claim and a
// checking CAS commit before any network exchange, the fetch runs outside
// the writer under the shared outbound client, and only a revision- and
// request-matching CAS publishes the result. A late result never overwrites
// a newer channel revision. Checking never downloads, installs or mutates
// the executable or image.
func (s *Server) CheckUpdate(ctx context.Context, check api.UpdateCheck) (api.UpdateStatus, error) {
	if check.Channel != updateChannelStable && check.Channel != updateChannelEdge {
		return api.UpdateStatus{}, api.ErrUpdateInvalid
	}
	expected, ok := parseDecimalRevision(check.ExpectedRevision)
	if !ok {
		return api.UpdateStatus{}, api.ErrUpdateInvalid
	}
	if epoch, ok := parseDecimalRevision(check.RestoreEpoch); !ok || epoch < 1 {
		return api.UpdateStatus{}, api.ErrUpdateInvalid
	}
	b, err := s.updateBackend()
	if err != nil {
		return api.UpdateStatus{}, err
	}
	actor, ok := auth.ActorFrom(ctx)
	if !ok {
		return api.UpdateStatus{}, api.ErrUpdateForbidden
	}
	payload := sha256Hex(check.Channel + "|" + check.RestoreEpoch + "|" + check.ExpectedRevision)

	// Phase 1: claim the request and move the channel to checking, in one
	// write transaction, under a fresh current-authority recheck.
	var (
		principalRef string
		epoch        int64
		done         *api.UpdateStatus
		busy         *api.UpdateStatus
	)
	claimErr := b.DB.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		p, err := actor.Recheck(ctx, q, auth.RightProvidersManage, time.Now().UTC(), s)
		if err != nil {
			return err
		}
		if !p.Has(auth.RightAccountsManage) {
			return api.ErrUpdateForbidden
		}
		principalRef = p.Key()
		if principalRef == "" {
			principalRef = "cred:" + actor.Credential()
		}
		inst, err := q.GetInstallation(ctx)
		if err != nil {
			return err
		}
		epoch = inst.RestoreEpoch
		if check.RestoreEpoch != strconv.FormatInt(epoch, 10) {
			return api.ErrUpdateConflict
		}
		found, err := q.FindOpsRequest(ctx, storedb.FindOpsRequestParams{
			InstallationEpoch: epoch, PrincipalRef: principalRef,
			Operation: updateOperationCheck, RequestID: check.RequestID,
		})
		if err == nil {
			if found.PayloadSha256 != payload {
				return api.ErrUpdateRequest
			}
			switch found.State {
			case "retired":
				return api.ErrUpdateRetired
			case "completed":
				st, serr := s.readUpdateTx(ctx, q, b, check.Channel)
				if serr != nil {
					return serr
				}
				done = &st
				return nil
			case "accepted":
				st, serr := s.readUpdateTx(ctx, q, b, check.Channel)
				if serr != nil {
					return serr
				}
				busy = &st
				return nil
			default:
				return api.ErrUpdateRequest
			}
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		row, err := q.GetOpsUpdate(ctx, check.Channel)
		if err != nil {
			return err
		}
		if row.Revision != expected {
			return &api.UpdateConflictError{CurrentRevision: strconv.FormatInt(row.Revision, 10)}
		}
		if err := q.InsertOpsRequest(ctx, storedb.InsertOpsRequestParams{
			InstallationEpoch: epoch, PrincipalRef: principalRef,
			Operation: updateOperationCheck, RequestID: check.RequestID,
			PayloadSha256: payload, CreatedAt: time.Now().UTC().Unix(),
		}); err != nil {
			return err
		}
		n, err := q.CASOpsUpdate(ctx, storedb.CasOpsUpdateParams{
			State: "checking", Channel: check.Channel, Revision: expected, OldState: row.State,
			RequestID: sql.NullString{String: check.RequestID, Valid: true},
		})
		if err != nil {
			return err
		}
		if n != 1 {
			return api.ErrUpdateConflict
		}
		return nil
	})
	if claimErr != nil {
		return api.UpdateStatus{}, mapUpdateErr(ctx, b, claimErr)
	}
	if done != nil {
		return *done, nil
	}
	if busy != nil {
		return api.UpdateStatus{}, api.ErrUpdateBusy
	}

	// Phase 2: the exchange, outside any writer, under one 15s deadline.
	// The shared outbound client owns retries and budgets; there is no
	// outer retry here.
	fetchCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	version, sourceRevision, fetchErr := s.fetchUpdate(fetchCtx, b, check.Channel)

	// Phase 3: publish through the revision CAS, or record the honest
	// failure state. Authority is rechecked in this transaction; a revoked
	// actor's result is fenced to unavailable, never published current.
	checkingRevision := expected + 1
	var out api.UpdateStatus
	finishErr := b.DB.Write(ctx, func(tx *sql.Tx) error {
		q := storedb.New(tx)
		p, rerr := actor.Recheck(ctx, q, auth.RightProvidersManage, time.Now().UTC(), s)
		revoked := rerr != nil || !p.Has(auth.RightAccountsManage)
		var state, reason string
		var available sql.NullString
		var checkedAt sql.NullInt64
		var srcRev sql.NullString
		switch {
		case revoked:
			state, reason = "unavailable", "authority_revoked"
		case fetchErr != nil:
			reason = updateFetchReason(fetchErr)
			if errors.Is(fetchErr, errUpdateFetchInvalid) {
				state = "error"
			} else {
				state = "unavailable"
			}
		default:
			checkedAt = sql.NullInt64{Int64: time.Now().UTC().Unix(), Valid: true}
			if sourceRevision != "" {
				srcRev = sql.NullString{String: sourceRevision, Valid: true}
			}
			if updateVersionAvailable(b.Version, version) {
				state = "available"
				available = sql.NullString{String: version, Valid: true}
			} else {
				state = "current"
			}
		}
		var reasonNull sql.NullString
		if reason != "" {
			reasonNull = sql.NullString{String: reason, Valid: true}
		}
		// A zero-row CAS is a fenced late result: publish nothing, but the
		// request still completes so a replay converges to the durable row
		// instead of re-running the exchange. A real error rolls back.
		if _, err := q.CASOpsUpdate(ctx, storedb.CasOpsUpdateParams{
			State: state, AvailableVersion: available, CheckedAt: checkedAt,
			SourceRevision: srcRev, ReasonCode: reasonNull,
			RequestID: sql.NullString{String: check.RequestID, Valid: true},
			Channel:   check.Channel, Revision: checkingRevision, OldState: "checking",
		}); err != nil {
			return err
		}
		if _, err := q.CompleteOpsRequest(ctx, storedb.CompleteOpsRequestParams{
			InstallationEpoch: epoch, PrincipalRef: principalRef,
			Operation: updateOperationCheck, RequestID: check.RequestID,
		}); err != nil {
			return err
		}
		st, serr := s.readUpdateTx(ctx, q, b, check.Channel)
		if serr != nil {
			return serr
		}
		out = st
		return nil
	})
	if finishErr != nil {
		return api.UpdateStatus{}, finishErr
	}
	return out, nil
}

func mapUpdateErr(_ context.Context, b *Backend, err error) error {
	switch {
	case errors.Is(err, api.ErrUpdateForbidden), errors.Is(err, auth.ErrForbidden), errors.Is(err, auth.ErrSessionInvalid):
		return api.ErrUpdateForbidden
	case errors.Is(err, api.ErrUpdateConflict), errors.Is(err, api.ErrUpdateRequest),
		errors.Is(err, api.ErrUpdateRetired), errors.Is(err, api.ErrUpdateInvalid):
		return err
	default:
		return err
	}
}

func (s *Server) readUpdateTx(ctx context.Context, q *storedb.Queries, b *Backend, channel string) (api.UpdateStatus, error) {
	inst, err := q.GetInstallation(ctx)
	if err != nil {
		return api.UpdateStatus{}, err
	}
	cfg, err := q.GetCurrentAuthConfiguration(ctx)
	if err != nil {
		return api.UpdateStatus{}, err
	}
	st := api.UpdateStatus{
		InstallationID:     inst.InstallID,
		RestoreEpoch:       strconv.FormatInt(inst.RestoreEpoch, 10),
		PermissionRevision: strconv.FormatInt(cfg.PermissionRevision, 10),
		Revision:           "1",
		CurrentVersion:     b.Version,
		Channel:            channel,
		State:              "unchecked",
		Source:             updateSourceFor(channel),
	}
	row, err := q.GetOpsUpdate(ctx, channel)
	if errors.Is(err, sql.ErrNoRows) {
		return st, nil
	}
	if err != nil {
		return api.UpdateStatus{}, err
	}
	return mapOpsUpdate(row, st), nil
}

func updateFetchReason(err error) string {
	switch {
	case errors.Is(err, errUpdateFetchTimeout):
		return "update_timeout"
	case errors.Is(err, errUpdateFetchInvalid):
		return "update_response_invalid"
	case errors.Is(err, errUpdateNoSource):
		return "update_source_unavailable"
	default:
		return "update_unavailable"
	}
}

func updateVersionAvailable(current, published string) bool {
	c := strings.TrimPrefix(strings.TrimSpace(current), "v")
	p := strings.TrimPrefix(strings.TrimSpace(published), "v")
	if p == "" || p == c {
		return false
	}
	cp, pp := strings.Split(c, "."), strings.Split(p, ".")
	for i := 0; i < len(cp) || i < len(pp); i++ {
		var cv, pv int
		if i < len(cp) {
			cv, _ = strconv.Atoi(cp[i])
		}
		if i < len(pp) {
			pv, _ = strconv.Atoi(pp[i])
		}
		if pv != cv {
			return pv > cv
		}
	}
	return false
}

func (s *Server) fetchUpdate(ctx context.Context, b *Backend, channel string) (string, string, error) {
	if b.UpdateFetch != nil {
		return b.UpdateFetch(ctx, channel)
	}
	if b.Outbound == nil {
		return "", "", errUpdateFetchUnavailable
	}
	raw := b.StableUpdateURL
	if channel == updateChannelEdge {
		raw = b.EdgeUpdateURL
		if raw == "" {
			return "", "", errUpdateNoSource
		}
	} else if raw == "" {
		raw = defaultStableUpdateURL
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil {
		return "", "", errUpdateFetchInvalid
	}
	port := u.Port()
	if port == "" {
		if u.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	host := u.Hostname()
	portNum, _ := strconv.Atoi(port)
	target := &outbound.Target{
		ID: "updates." + channel,
		Origin: outbound.Origin{
			Scheme: u.Scheme,
			Host:   host,
			Port:   portNum,
		},
		Private: isPrivateHost(host),
	}
	_ = target
	resp, err := b.Outbound.Do(ctx, outbound.Op{
		Name:           "updates.check",
		Target:         target,
		Method:         http.MethodGet,
		URL:            u,
		Safe:           true,
		Representation: channel,
	}, nil)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return "", "", errUpdateFetchTimeout
		}
		return "", "", errUpdateFetchUnavailable
	}
	if resp.Status != http.StatusOK {
		return "", "", errUpdateFetchUnavailable
	}
	var payload struct {
		TagName  string `json:"tag_name"`
		Version  string `json:"version"`
		Revision string `json:"revision"`
		Digest   string `json:"digest"`
	}
	if err := json.Unmarshal([]byte(resp.Body), &payload); err != nil {
		return "", "", errUpdateFetchInvalid
	}
	version := payload.TagName
	if version == "" {
		version = payload.Version
	}
	version = strings.TrimSpace(version)
	if version == "" || len(version) > 64 {
		return "", "", errUpdateFetchInvalid
	}
	srcRev := payload.Revision
	if srcRev == "" {
		srcRev = payload.Digest
	}
	if srcRev == "" {
		srcRev = version
	}
	if len(srcRev) > 128 {
		srcRev = srcRev[:128]
	}
	return version, srcRev, nil
}

func isPrivateHost(host string) bool {
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()
}
