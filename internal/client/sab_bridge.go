package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// DecypharrSAB is the explicit Decypharr 2.7 partial SABnzbd-emulation
// profile inside the SABnzbd family. The profile is configured, never
// autodetected: the bridge answers version 4.5.0, and that string does not
// identify a native SABnzbd build. Its add allocates a fresh UUID per
// request, so the same NZB submitted twice is two items, never content
// dedupe. Queue/history name=delete on the bridge forces its payload branch
// (an ignored del_files=false cannot be sent as record-only), and top-level
// mode=delete is unsupported, so removal stays an executable refusal here
// instead of an inherited native verb.
const (
	DecypharrSABImplementation = "decypharr_sab"
	DecypharrSABVersion        = "2.7"
	DecypharrSABAPIVersion     = "4.5.0"
)

type DecypharrSAB struct {
	*SABnzbd
}

func NewDecypharrSAB(cfg ClientConfig, httpClient *outbound.Client, creds map[string][]byte) (*DecypharrSAB, error) {
	if cfg.Kind != ClientSABnzbd || cfg.Implementation != DecypharrSABImplementation ||
		cfg.Version != DecypharrSABVersion || cfg.APIVersion != DecypharrSABAPIVersion ||
		httpClient == nil || len(creds["apiKey"]) == 0 {
		return nil, ErrConfigField
	}
	return &DecypharrSAB{SABnzbd: &SABnzbd{cfg: cfg, http: httpClient, creds: creds}}, nil
}

// Test requires the exact emulated version. A native SABnzbd at the same
// origin is a misconfiguration, not a passing bridge.
func (d *DecypharrSAB) Test(ctx context.Context) error {
	response, err := d.http.Do(ctx, outbound.Op{
		Name:   "decypharr_sab.version",
		Target: d.target(),
		Method: http.MethodGet,
		URL:    d.api("version", nil),
		Safe:   true,
	}, nil)
	if err != nil {
		return err
	}
	var parsed sabVersionResponse
	if err := json.Unmarshal([]byte(response.Body), &parsed); err != nil {
		return fmt.Errorf("client: decypharr_sab version: %w", err)
	}
	if parsed.Version != DecypharrSABAPIVersion || (parsed.Status != nil && !*parsed.Status) {
		return fmt.Errorf("%w: decypharr_sab profile mismatch", ErrSABRefused)
	}
	return nil
}

type sabBridgeAddResponse struct {
	Status bool     `json:"status"`
	Error  string   `json:"error"`
	NZOIDs []string `json:"nzo_ids"`
}

// Add accepts only the bridge's truthful local result: status true, an empty
// error, and an allocated nzo_id. A nonempty error refuses even when an id
// rides along, and status true without an id invents no item. A transport
// failure propagates as the unknown outcome the grab retains; the driver
// never resends.
func (d *DecypharrSAB) Add(ctx context.Context, submission Submission, artifact Artifact) (ItemRef, error) {
	if submission.ClientID != d.cfg.ID || submission.Protocol != ProtocolUsenet || artifact.SizeBytes <= 0 || artifact.Open == nil {
		return ItemRef{}, ErrConfigField
	}
	body, contentType, err := multipartArtifact(ctx, artifact, "name", submission.Title+".nzb", "application/x-nzb", []formField{
		{name: "cat", value: d.cfg.Category},
	}, randomBoundary)
	if err != nil {
		return ItemRef{}, err
	}
	response, err := d.http.Do(ctx, outbound.Op{
		Name:        "decypharr_sab.add",
		Target:      d.target(),
		Method:      http.MethodPost,
		URL:         d.api("addfile", nil),
		RequestBody: body,
		ContentType: contentType,
	}, nil)
	if err != nil {
		return ItemRef{}, err
	}
	var parsed sabBridgeAddResponse
	if err := json.Unmarshal([]byte(response.Body), &parsed); err != nil {
		return ItemRef{}, fmt.Errorf("client: decypharr_sab add: %w", err)
	}
	if !parsed.Status || parsed.Error != "" || len(parsed.NZOIDs) == 0 || parsed.NZOIDs[0] == "" {
		return ItemRef{}, ErrSABRefused
	}
	return ItemRef{ClientID: d.cfg.ID, ItemID: parsed.NZOIDs[0]}, nil
}

// Remove refuses before any send: the bridge's queue/history delete forces
// payload deletion and its ack proves neither disposal nor finalization, so
// a record-only removal through this profile would destroy the payload it
// must preserve. The removal intent stays retained and unmet instead.
func (d *DecypharrSAB) Remove(_ context.Context, _ ItemRef) error {
	return ErrUnsupportedControl
}

// RdtSAB is the explicit rdt-client 2.0.142 partial SABnzbd-emulation
// profile (emulated version 4.4.0) inside the SABnzbd family. The profile
// is configured, never autodetected. Its add is a local admission only:
// the bridge answers status true with a file-domain MD5 identity before
// its asynchronous backend accepts anything, so that answer never proves
// provider acceptance, host finalization or removal. The same NZB sent
// by URL string carries a different MD5 domain and does not converge
// with the file identity. FinishedAction=None may acknowledge no effect,
// so removal stays an executable refusal here.
const (
	RdtSABImplementation = "rdt_sab"
	RdtSABVersion        = "2.0.142"
	RdtSABAPIVersion     = "4.4.0"
)

type RdtSAB struct {
	*SABnzbd
}

func NewRdtSAB(cfg ClientConfig, httpClient *outbound.Client, creds map[string][]byte) (*RdtSAB, error) {
	if cfg.Kind != ClientSABnzbd || cfg.Implementation != RdtSABImplementation ||
		cfg.Version != RdtSABVersion || cfg.APIVersion != RdtSABAPIVersion ||
		httpClient == nil || len(creds["apiKey"]) == 0 {
		return nil, ErrConfigField
	}
	return &RdtSAB{SABnzbd: &SABnzbd{cfg: cfg, http: httpClient, creds: creds}}, nil
}

// Test requires the exact emulated version and a present true status. The
// bridge envelope is nullable: a missing or null status stays unknown and
// never passes as success.
func (r *RdtSAB) Test(ctx context.Context) error {
	response, err := r.http.Do(ctx, outbound.Op{
		Name:   "rdt_sab.version",
		Target: r.target(),
		Method: http.MethodGet,
		URL:    r.api("version", nil),
		Safe:   true,
	}, nil)
	if err != nil {
		return err
	}
	var parsed sabVersionResponse
	if err := json.Unmarshal([]byte(response.Body), &parsed); err != nil {
		return fmt.Errorf("client: rdt_sab version: %w", err)
	}
	if parsed.Version != RdtSABAPIVersion || parsed.Status == nil || !*parsed.Status {
		return fmt.Errorf("%w: rdt_sab profile mismatch", ErrSABRefused)
	}
	return nil
}

type rdtSABAddResponse struct {
	Status *bool    `json:"status"`
	Error  string   `json:"error"`
	NZOIDs []string `json:"nzo_ids"`
}

// Add accepts only a present status true, an empty error, and the bridge's
// returned identity. That is local admission, not provider acceptance: a
// transport failure propagates as the unknown outcome the grab retains,
// and the driver never resends.
func (r *RdtSAB) Add(ctx context.Context, submission Submission, artifact Artifact) (ItemRef, error) {
	if submission.ClientID != r.cfg.ID || submission.Protocol != ProtocolUsenet || artifact.SizeBytes <= 0 || artifact.Open == nil {
		return ItemRef{}, ErrConfigField
	}
	body, contentType, err := multipartArtifact(ctx, artifact, "name", submission.Title+".nzb", "application/x-nzb", []formField{
		{name: "cat", value: r.cfg.Category},
	}, randomBoundary)
	if err != nil {
		return ItemRef{}, err
	}
	response, err := r.http.Do(ctx, outbound.Op{
		Name:        "rdt_sab.add",
		Target:      r.target(),
		Method:      http.MethodPost,
		URL:         r.api("addfile", nil),
		RequestBody: body,
		ContentType: contentType,
	}, nil)
	if err != nil {
		return ItemRef{}, err
	}
	var parsed rdtSABAddResponse
	if err := json.Unmarshal([]byte(response.Body), &parsed); err != nil {
		return ItemRef{}, fmt.Errorf("client: rdt_sab add: %w", err)
	}
	if parsed.Status == nil || !*parsed.Status || parsed.Error != "" || len(parsed.NZOIDs) == 0 || parsed.NZOIDs[0] == "" {
		return ItemRef{}, ErrSABRefused
	}
	return ItemRef{ClientID: r.cfg.ID, ItemID: parsed.NZOIDs[0]}, nil
}

// Observe never credits the bridge's early local Completed: it can cover
// excluded, no-download or unpack-skipped branches, so it proves neither
// selection nor readiness. Nullable queue/history envelopes read as the
// empty snapshot the inherited reader returns, never fabricated success.
func (r *RdtSAB) Observe(ctx context.Context) ([]ItemObservation, error) {
	obs, err := r.SABnzbd.Observe(ctx)
	if err != nil {
		return nil, err
	}
	for i := range obs {
		if obs[i].State == ItemCompleted {
			obs[i].State = ItemDownloading
			obs[i].Reason = "postprocessing"
			obs[i].ContentPath = ""
		}
	}
	return obs, nil
}

// Remove refuses before any send: a FinishedAction=None acknowledgement
// can mean no effect at all, and no answer here proves record-only
// disposal of the payload. The removal intent stays retained and unmet.
func (r *RdtSAB) Remove(_ context.Context, _ ItemRef) error {
	return ErrUnsupportedControl
}
