package client

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// DecypharrQBit is the explicit Decypharr 2.7 qBit-emulation profile inside
// the qBittorrent family. The profile is configured, never autodetected: the
// bridge answers the emulated app v4.3.2 / Web API 2.7 version strings, and
// neither string identifies a native qBittorrent build. Controls the bridge
// handlers do not actually perform (pause/resume/recheck are no-ops upstream,
// add ignores paused/stopped) stay executable refusals here instead of
// inherited native verbs.
const (
	DecypharrQBitImplementation = "decypharr_qbit"
	DecypharrQBitVersion        = "2.7"
	DecypharrQBitAPIVersion     = "2.7"

	decypharrQBitAppVersion = "v4.3.2"
)

// ErrUnsupportedControl: the configured profile cannot perform the control.
// No wire call is made; the bridge's own handler is a no-op or destructive,
// so reporting success would be fiction.
var ErrUnsupportedControl = errors.New("client: unsupported_control")

// ErrAddUncorroborated: the bridge answered an add with an empty success
// body but the exact hash is not observable afterwards. The submission may
// already have reached the backing provider, so the outcome is unknown and
// the hash rides back for reconciliation; it is never an acceptance.
var ErrAddUncorroborated = errors.New("client: add_uncorroborated")

type DecypharrQBit struct {
	*QBittorrent
}

func NewDecypharrQBit(cfg ClientConfig, httpClient *outbound.Client, creds map[string][]byte) (*DecypharrQBit, error) {
	if cfg.Kind != ClientQBittorrent || cfg.Implementation != DecypharrQBitImplementation ||
		cfg.Version != DecypharrQBitVersion || cfg.APIVersion != DecypharrQBitAPIVersion ||
		httpClient == nil || len(creds["username"]) == 0 || len(creds["password"]) == 0 {
		return nil, ErrConfigField
	}
	return &DecypharrQBit{QBittorrent: &QBittorrent{cfg: cfg, http: httpClient, creds: creds}}, nil
}

// Test requires the exact emulated version pair. A native qBittorrent at the
// same origin is a misconfiguration, not a passing bridge.
func (d *DecypharrQBit) Test(ctx context.Context) error {
	for path, want := range map[string]string{
		"/api/v2/app/version":       decypharrQBitAppVersion,
		"/api/v2/app/webapiVersion": DecypharrQBitAPIVersion,
	} {
		response, err := d.authenticated(ctx, outbound.Op{
			Name:   "decypharr_qbit.version",
			Method: http.MethodGet,
			URL:    &url.URL{Scheme: d.cfg.OriginScheme, Host: net.JoinHostPort(d.cfg.OriginHost, strconv.Itoa(d.cfg.OriginPort)), Path: path},
			Safe:   true,
		})
		if err != nil {
			return err
		}
		if strings.TrimSpace(response.Body) != want {
			return fmt.Errorf("%w: decypharr_qbit profile mismatch at %s", ErrClientRejected, path)
		}
	}
	return nil
}

func (d *DecypharrQBit) Add(ctx context.Context, submission Submission, artifact Artifact) (ItemRef, error) {
	if submission.ClientID != d.cfg.ID || submission.Protocol != ProtocolTorrent || artifact.SizeBytes <= 0 || artifact.Open == nil {
		return ItemRef{}, ErrConfigField
	}
	hash := torrentInfoHash(ctx, artifact)
	if err := d.login(ctx); err != nil {
		return ItemRef{}, err
	}
	// The bridge add handler does not consume paused/stopped fields, so no
	// start-paused or metadata-stop claim is sent or implied.
	body, contentType, err := multipartArtifact(ctx, artifact, "torrents", submission.Title+".torrent", "application/x-bittorrent", []formField{
		{name: "category", value: d.cfg.Category},
	}, randomBoundary)
	if err != nil {
		return ItemRef{}, err
	}
	response, err := d.authenticated(ctx, outbound.Op{
		Name:        "decypharr_qbit.add",
		Method:      http.MethodPost,
		URL:         &url.URL{Scheme: d.cfg.OriginScheme, Host: net.JoinHostPort(d.cfg.OriginHost, strconv.Itoa(d.cfg.OriginPort)), Path: "/api/v2/torrents/add"},
		RequestBody: body,
		ContentType: contentType,
	})
	if err != nil {
		return d.outcomeRef(ctx, hash, err), err
	}
	if strings.TrimSpace(response.Body) == "Fails." {
		return ItemRef{ClientID: d.cfg.ID}, fmt.Errorf("%w: decypharr_qbit refused the torrent", ErrClientRejected)
	}
	return d.corroborate(ctx, hash)
}

func (d *DecypharrQBit) AddMagnet(ctx context.Context, submission Submission, magnet string) (ItemRef, error) {
	if submission.ClientID != d.cfg.ID || submission.Protocol != ProtocolTorrent || !strings.HasPrefix(magnet, "magnet:") {
		return ItemRef{}, ErrConfigField
	}
	hash := magnetInfoHash(magnet)
	if err := d.login(ctx); err != nil {
		return ItemRef{}, err
	}
	response, err := d.authenticated(ctx, outbound.Op{
		Name:        "decypharr_qbit.add_magnet",
		Method:      http.MethodPost,
		URL:         &url.URL{Scheme: d.cfg.OriginScheme, Host: net.JoinHostPort(d.cfg.OriginHost, strconv.Itoa(d.cfg.OriginPort)), Path: "/api/v2/torrents/add"},
		Body:        url.Values{"urls": {magnet}}.Encode(),
		ContentType: "application/x-www-form-urlencoded",
	})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return d.outcomeRef(ctx, hash, ctxErr), ctxErr
		}
		return d.outcomeRef(ctx, hash, err), err
	}
	if strings.TrimSpace(response.Body) == "Fails." {
		return ItemRef{ClientID: d.cfg.ID}, fmt.Errorf("%w: decypharr_qbit refused the magnet", ErrClientRejected)
	}
	return d.corroborate(ctx, hash)
}

// corroborate is the exact-hash info lookup an empty bridge success requires.
// Found accepts; anything else (absent entry, unreadable info, no local hash)
// stays unknown with the hash retained, because the bridge contacts the
// backing provider before persisting its queue entry and a persistence
// failure after submission is genuinely ambiguous. Never resends.
func (d *DecypharrQBit) corroborate(ctx context.Context, hash string) (ItemRef, error) {
	if hash != "" {
		if _, err := d.Locate(ctx, ItemRef{ClientID: d.cfg.ID, ItemID: hash}); err == nil {
			return ItemRef{ClientID: d.cfg.ID, ItemID: hash}, nil
		}
	}
	return ItemRef{ClientID: d.cfg.ID, ItemID: hash}, fmt.Errorf("%w: %w", ErrAddUncorroborated,
		&outbound.Error{Reason: "add_uncorroborated", Unknown: true, Params: map[string]string{"profile": DecypharrQBitImplementation}})
}

// Remove refuses: the bridge delete handler drives host-side queue cleanup
// over its DownloadPath, which cannot prove Boxset's record-only disposal.
// The removal intent stays retained and unmet instead of emulated.
func (d *DecypharrQBit) Remove(_ context.Context, _ ItemRef) error {
	return ErrUnsupportedControl
}

// Pause, Resume and Recheck refuse: the bridge handlers exist but only
// return true without stopping, resuming or verifying anything.
func (d *DecypharrQBit) Pause(_ context.Context, _ ItemRef) error   { return ErrUnsupportedControl }
func (d *DecypharrQBit) Resume(_ context.Context, _ ItemRef) error  { return ErrUnsupportedControl }
func (d *DecypharrQBit) Recheck(_ context.Context, _ ItemRef) error { return ErrUnsupportedControl }
