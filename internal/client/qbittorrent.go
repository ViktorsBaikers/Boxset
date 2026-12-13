package client

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"

	"github.com/ViktorsBaikers/Boxset/internal/decode"
	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// QBittorrent is the real qBittorrent protocol participant. The configured
// origin is the only destination it reaches; credentials are the configured
// field bindings, and a confirmed SPKI pin is applied by the composed outbound
// transport when the configuration carries one.
type QBittorrent struct {
	cfg     ClientConfig
	http    *outbound.Client
	creds   map[string][]byte
	mu      sync.Mutex
	loginMu sync.Mutex
	cookie  string // the issued "name=value" pair, sent verbatim
}

// NewQBittorrent builds the driver from one loaded configuration and its
// resolved credential values.
func NewQBittorrent(cfg ClientConfig, httpClient *outbound.Client, creds map[string][]byte) (*QBittorrent, error) {
	if cfg.Kind != ClientQBittorrent || cfg.Implementation == DecypharrQBitImplementation || cfg.Implementation == RdtQBitImplementation || httpClient == nil || len(creds["username"]) == 0 || len(creds["password"]) == 0 {
		return nil, ErrConfigField
	}
	return &QBittorrent{cfg: cfg, http: httpClient, creds: creds}, nil
}

func (q *QBittorrent) target() *outbound.Target {
	return &outbound.Target{ID: q.cfg.ID, Origin: outbound.Origin{Scheme: q.cfg.OriginScheme, Host: q.cfg.OriginHost, Port: q.cfg.OriginPort}, Private: true}
}

func (q *QBittorrent) cookieCredential() *outbound.Credential {
	return &outbound.Credential{Header: "Cookie", Value: func(context.Context) ([]byte, error) {
		q.mu.Lock()
		defer q.mu.Unlock()
		if q.cookie == "" {
			return nil, ErrConfigField
		}
		return []byte(q.cookie), nil
	}}
}

func (q *QBittorrent) login(ctx context.Context) error {
	q.loginMu.Lock()
	defer q.loginMu.Unlock()
	return q.loginLocked(ctx)
}

// loginLocked is login with loginMu already held, so renew can clear a refused
// cookie and log in without dropping the serialization between the two.
func (q *QBittorrent) loginLocked(ctx context.Context) error {
	q.mu.Lock()
	cookie := q.cookie
	q.mu.Unlock()
	if cookie != "" {
		return nil
	}
	form := url.Values{"username": {string(q.creds["username"])}, "password": {string(q.creds["password"])}}.Encode()
	op := outbound.Op{
		Name:        "qbittorrent.login",
		Target:      q.target(),
		Method:      http.MethodPost,
		URL:         &url.URL{Scheme: q.cfg.OriginScheme, Host: net.JoinHostPort(q.cfg.OriginHost, strconv.Itoa(q.cfg.OriginPort)), Path: "/api/v2/auth/login"},
		Body:        form,
		ContentType: "application/x-www-form-urlencoded",
	}
	response, err := q.http.Do(ctx, op, nil)
	if err != nil {
		return err
	}
	if strings.TrimSpace(response.Body) == "Fails." {
		return fmt.Errorf("%w: qbittorrent login refused", ErrClientRejected)
	}
	accepted := "QBT_SID_" + strconv.Itoa(q.cfg.OriginPort)
	for _, header := range response.Header.Values("Set-Cookie") {
		pair := strings.TrimSpace(strings.SplitN(header, ";", 2)[0])
		if name, value, ok := strings.Cut(pair, "="); ok && value != "" && (name == "SID" || name == accepted) {
			q.mu.Lock()
			q.cookie = pair
			q.mu.Unlock()
			return nil
		}
	}
	return errors.New("client: qbittorrent login returned no session")
}

// authenticated sends one cookie-bearing call. A cached session cookie the peer refuses
// (HTTP 401/403) is dropped, one fresh login replaces it, and the call is
// retried once; an auth refusal applied nothing, so the retry is safe.
func (q *QBittorrent) authenticated(ctx context.Context, op outbound.Op) (outbound.Response, error) {
	if err := q.login(ctx); err != nil {
		return outbound.Response{}, err
	}
	op.Target = q.target()
	op.Target.Credential = q.cookieCredential()
	q.mu.Lock()
	refused := q.cookie
	q.mu.Unlock()
	response, err := q.http.Do(ctx, op, nil)
	if !authRefused(err) {
		return response, err
	}
	if err := q.renew(ctx, refused); err != nil {
		return outbound.Response{}, err
	}
	op.Target = q.target()
	op.Target.Credential = q.cookieCredential()
	return q.http.Do(ctx, op, nil)
}

// renew drops the refused cookie only if it is still the cached one — a
// concurrent renewal may already have installed a fresh session, which must
// survive — then logs in once. loginMu serializes concurrent renewals into one
// physical login.
func (q *QBittorrent) renew(ctx context.Context, refused string) error {
	q.loginMu.Lock()
	defer q.loginMu.Unlock()
	q.mu.Lock()
	if q.cookie == refused {
		q.cookie = ""
	}
	q.mu.Unlock()
	return q.loginLocked(ctx)
}

// authRefused reports an outbound auth refusal, so a cached session is replaced
// instead of being retried forever.
func authRefused(err error) bool {
	var refusal *outbound.Error
	if !errors.As(err, &refusal) {
		return false
	}
	status := refusal.Params["status"]
	return status == strconv.Itoa(http.StatusUnauthorized) || status == strconv.Itoa(http.StatusForbidden)
}

func (q *QBittorrent) Test(ctx context.Context) error {
	_, err := q.authenticated(ctx, outbound.Op{
		Name:   "qbittorrent.version",
		Method: http.MethodGet,
		URL:    &url.URL{Scheme: q.cfg.OriginScheme, Host: net.JoinHostPort(q.cfg.OriginHost, strconv.Itoa(q.cfg.OriginPort)), Path: "/api/v2/app/version"},
		Safe:   true,
	})
	return err
}

func (q *QBittorrent) Add(ctx context.Context, submission Submission, artifact Artifact) (ItemRef, error) {
	if submission.ClientID != q.cfg.ID || submission.Protocol != ProtocolTorrent || artifact.SizeBytes <= 0 || artifact.Open == nil {
		return ItemRef{}, ErrConfigField
	}
	hash := torrentInfoHash(ctx, artifact)
	if err := q.login(ctx); err != nil {
		return ItemRef{}, err
	}
	body, contentType, err := multipartArtifact(ctx, artifact, "torrents", submission.Title+".torrent", "application/x-bittorrent", []formField{
		{name: "category", value: q.cfg.Category},
		{name: "paused", value: q.cfg.Settings["startPaused"]},
	}, randomBoundary)
	if err != nil {
		return ItemRef{}, err
	}
	response, err := q.authenticated(ctx, outbound.Op{
		Name:        "qbittorrent.add",
		Method:      http.MethodPost,
		URL:         &url.URL{Scheme: q.cfg.OriginScheme, Host: net.JoinHostPort(q.cfg.OriginHost, strconv.Itoa(q.cfg.OriginPort)), Path: "/api/v2/torrents/add"},
		RequestBody: body,
		ContentType: contentType,
	})
	if err != nil {
		return q.outcomeRef(ctx, hash, err), err
	}
	if strings.TrimSpace(response.Body) == "Fails." {
		return ItemRef{ClientID: q.cfg.ID}, fmt.Errorf("%w: qbittorrent refused the torrent", ErrClientRejected)
	}
	// qBittorrent's add endpoint does not return the new hash; the locally
	// computed infohash is the exact identity the next observation reconciles.
	return ItemRef{ClientID: q.cfg.ID, ItemID: hash}, nil
}

// AddMagnet submits one recorded magnet redirect to the configured origin. The
// magnet travels as the add endpoint's urls field; no local file is opened.
func (q *QBittorrent) AddMagnet(ctx context.Context, submission Submission, magnet string) (ItemRef, error) {
	if submission.ClientID != q.cfg.ID || submission.Protocol != ProtocolTorrent || !strings.HasPrefix(magnet, "magnet:") {
		return ItemRef{}, ErrConfigField
	}
	hash := magnetInfoHash(magnet)
	if err := q.login(ctx); err != nil {
		return ItemRef{}, err
	}
	response, err := q.authenticated(ctx, outbound.Op{
		Name:        "qbittorrent.add_magnet",
		Method:      http.MethodPost,
		URL:         &url.URL{Scheme: q.cfg.OriginScheme, Host: net.JoinHostPort(q.cfg.OriginHost, strconv.Itoa(q.cfg.OriginPort)), Path: "/api/v2/torrents/add"},
		Body:        url.Values{"urls": {magnet}}.Encode(),
		ContentType: "application/x-www-form-urlencoded",
	})
	if err != nil {
		// Keep the caller's own end as the refusal cause instead of an opaque
		// mutation outcome; a reconcile still treats both as unknown.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return q.outcomeRef(ctx, hash, ctxErr), ctxErr
		}
		return q.outcomeRef(ctx, hash, err), err
	}
	if strings.TrimSpace(response.Body) == "Fails." {
		return ItemRef{ClientID: q.cfg.ID}, fmt.Errorf("%w: qbittorrent refused the magnet", ErrClientRejected)
	}
	// The add endpoint returns no hash; the magnet's btih is the exact identity
	// the next observation reconciles.
	return ItemRef{ClientID: q.cfg.ID, ItemID: hash}, nil
}

// torrentInfoHash reads one fresh artifact open and returns its v1 infohash
// under the artifact's own size bound. An artifact that does not decode keeps
// the empty identity; the upload path still surfaces its own refusal.
func torrentInfoHash(ctx context.Context, artifact Artifact) string {
	rc, err := artifact.Open(ctx)
	if err != nil {
		return ""
	}
	defer func() { _ = rc.Close() }()
	manifest, err := decode.Torrent(rc, artifact.SizeBytes)
	if err != nil {
		return ""
	}
	return manifest.InfoHashV1
}

// magnetInfoHash reads the btih identity of one magnet as the lowercase hex
// qBittorrent reports, accepting the 40-character hex and 32-character base32
// forms. Any other shape stays empty and never matches an observation.
func magnetInfoHash(magnet string) string {
	parsed, err := url.Parse(magnet)
	if err != nil {
		return ""
	}
	value, ok := strings.CutPrefix(strings.ToLower(parsed.Query().Get("xt")), "urn:btih:")
	if !ok {
		return ""
	}
	if len(value) == 40 {
		if _, err := hex.DecodeString(value); err == nil {
			return value
		}
		return ""
	}
	if len(value) == 32 {
		raw, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(value))
		if err == nil && len(raw) == 20 {
			return hex.EncodeToString(raw)
		}
	}
	return ""
}

// outcomeRef is the item identity an unsuccessful add returns. The hash rides
// back only when the peer may already have applied the submission (an unknown
// mutation outcome or a caller end mid-send), so reconciliation can observe
// that exact hash instead of guessing; a definite refusal invents no item.
func (q *QBittorrent) outcomeRef(ctx context.Context, hash string, err error) ItemRef {
	refusal := &outbound.Error{}
	if hash != "" && (errors.As(err, &refusal) && refusal.Unknown || ctx.Err() != nil) {
		return ItemRef{ClientID: q.cfg.ID, ItemID: hash}
	}
	return ItemRef{ClientID: q.cfg.ID}
}

type torrentInfo struct {
	Hash  string `json:"hash"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	State string `json:"state"`
}

func (q *QBittorrent) Sync(ctx context.Context) ([]SelectedMember, error) {
	response, err := q.authenticated(ctx, outbound.Op{
		Name:   "qbittorrent.info",
		Method: http.MethodGet,
		URL:    &url.URL{Scheme: q.cfg.OriginScheme, Host: net.JoinHostPort(q.cfg.OriginHost, strconv.Itoa(q.cfg.OriginPort)), Path: "/api/v2/torrents/info"},
		Safe:   true,
	})
	if err != nil {
		return nil, err
	}
	var rows []torrentInfo
	if err := json.Unmarshal([]byte(response.Body), &rows); err != nil {
		return nil, fmt.Errorf("client: qbittorrent info: %w", err)
	}
	members := make([]SelectedMember, 0, len(rows))
	for _, row := range rows {
		members = append(members, SelectedMember{ItemRef: ItemRef{ClientID: q.cfg.ID, ItemID: row.Hash}, Name: row.Name, SizeBytes: row.Size})
	}
	return members, nil
}

func (q *QBittorrent) Locate(ctx context.Context, ref ItemRef) (SelectedMember, error) {
	if ref.ClientID != q.cfg.ID || ref.ItemID == "" {
		return SelectedMember{}, ErrItemNotFound
	}
	members, err := q.Sync(ctx)
	if err != nil {
		return SelectedMember{}, err
	}
	for _, member := range members {
		if strings.EqualFold(member.ItemID, ref.ItemID) {
			return member, nil
		}
	}
	return SelectedMember{}, ErrItemNotFound
}

func (q *QBittorrent) Remove(ctx context.Context, ref ItemRef) error {
	if ref.ClientID != q.cfg.ID || ref.ItemID == "" {
		return ErrItemNotFound
	}
	if err := q.login(ctx); err != nil {
		return err
	}
	form := url.Values{"hashes": {ref.ItemID}, "deleteFiles": {"false"}}.Encode()
	_, err := q.authenticated(ctx, outbound.Op{
		Name:        "qbittorrent.delete",
		Method:      http.MethodPost,
		URL:         &url.URL{Scheme: q.cfg.OriginScheme, Host: net.JoinHostPort(q.cfg.OriginHost, strconv.Itoa(q.cfg.OriginPort)), Path: "/api/v2/torrents/delete"},
		Body:        form,
		ContentType: "application/x-www-form-urlencoded",
	})
	return err
}

type formField struct {
	name  string
	value string
}

// ErrArtifactBoundary: the artifact contains the generated multipart boundary,
// so the exact framing could be forged or truncated; the upload is refused
// before any byte is written.
var ErrArtifactBoundary = errors.New("client: artifact_contains_boundary")

// ErrClientRejected: the configured client answered a well-formed submission
// with its own refusal. The hand-off failed at the remote end, not locally.
var ErrClientRejected = errors.New("client: rejected")

const (
	multipartBoundaryPrefix = "boxset-"
	multipartBoundaryBytes  = 16
)

// randomBoundary returns a fixed-length random token so the exact-length body
// stays constant while the boundary differs per physical attempt.
func randomBoundary() (string, error) {
	var raw [multipartBoundaryBytes]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return multipartBoundaryPrefix + hex.EncodeToString(raw[:]), nil
}

// multipartFraming builds the head and tail around one artifact file part.
func multipartFraming(boundary, field, filename, contentType string, fields []formField) (head, tail []byte) {
	var prefix bytes.Buffer
	for _, f := range fields {
		if f.value == "" {
			continue
		}
		fmt.Fprintf(&prefix, "--%s\r\nContent-Disposition: form-data; name=%q\r\n\r\n%s\r\n", boundary, f.name, f.value)
	}
	fmt.Fprintf(&prefix, "--%s\r\nContent-Disposition: form-data; name=%q; filename=%q\r\nContent-Type: %s\r\n\r\n", boundary, field, filename, contentType)
	return prefix.Bytes(), []byte("\r\n--" + boundary + "--\r\n")
}

// multipartArtifact builds one exact-length multipart body and returns its
// Content-Type value. The boundary is generated once, here, so the header can
// name the exact boundary every attempt frames with; each Open still refuses
// an artifact containing it. The boundary generator must return a
// fixed-length token so the exact length stays constant.
func multipartArtifact(ctx context.Context, artifact Artifact, field, filename, contentType string, fields []formField, boundary func() (string, error)) (*outbound.BodySource, string, error) {
	if artifact.Open == nil || artifact.SizeBytes <= 0 {
		return nil, "", ErrConfigField
	}
	sample := multipartBoundaryPrefix + strings.Repeat("0", multipartBoundaryBytes*2)
	token, err := boundary()
	if err != nil {
		return nil, "", err
	}
	if len(token) != len(sample) {
		return nil, "", ErrConfigField
	}
	head, tail := multipartFraming(sample, field, filename, contentType, fields)
	length := int64(len(head)) + artifact.SizeBytes + int64(len(tail))
	return &outbound.BodySource{
		Length: length,
		Open: func(ctx context.Context) (io.ReadCloser, error) {
			scan, err := artifact.Open(ctx)
			if err != nil {
				return nil, err
			}
			found, scanErr := readerContains(io.LimitReader(scan, artifact.SizeBytes), []byte(token))
			closeErr := scan.Close()
			if scanErr != nil {
				return nil, scanErr
			}
			if closeErr != nil {
				return nil, closeErr
			}
			if found {
				return nil, ErrArtifactBoundary
			}
			head, tail := multipartFraming(token, field, filename, contentType, fields)
			file, err := artifact.Open(ctx)
			if err != nil {
				return nil, err
			}
			return &joinedReadCloser{Reader: io.MultiReader(bytes.NewReader(head), file, bytes.NewReader(tail)), close: file.Close}, nil
		},
	}, "multipart/form-data; boundary=" + token, nil
}

// readerContains reports whether the stream carries the needle, keeping only
// the overlap tail between chunks.
func readerContains(r io.Reader, needle []byte) (bool, error) {
	if len(needle) == 0 {
		return false, nil
	}
	buf := make([]byte, 32*1024)
	keep := len(needle) - 1
	window := make([]byte, 0, len(buf)+keep)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			window = append(window, buf[:n]...)
			if bytes.Contains(window, needle) {
				return true, nil
			}
			if len(window) > keep {
				window = append(window[:0], window[len(window)-keep:]...)
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				return false, nil
			}
			return false, err
		}
	}
}

type joinedReadCloser struct {
	io.Reader
	close func() error
}

func (r *joinedReadCloser) Close() error { return r.close() }
