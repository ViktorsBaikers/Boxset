package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/ViktorsBaikers/Boxset/internal/outbound"
)

// SABnzbd is the real SABnzbd protocol participant. The configured API key
// travels only as the server's own query credential to the approved origin.
type SABnzbd struct {
	cfg   ClientConfig
	http  *outbound.Client
	creds map[string][]byte
}

// NewSABnzbd builds the driver from one loaded configuration and its resolved
// credential values.
func NewSABnzbd(cfg ClientConfig, httpClient *outbound.Client, creds map[string][]byte) (*SABnzbd, error) {
	if cfg.Kind != ClientSABnzbd || cfg.Implementation == DecypharrSABImplementation || cfg.Implementation == RdtSABImplementation || httpClient == nil || len(creds["apiKey"]) == 0 {
		return nil, ErrConfigField
	}
	return &SABnzbd{cfg: cfg, http: httpClient, creds: creds}, nil
}

func (s *SABnzbd) target() *outbound.Target {
	return &outbound.Target{
		ID:      s.cfg.ID,
		Origin:  outbound.Origin{Scheme: s.cfg.OriginScheme, Host: s.cfg.OriginHost, Port: s.cfg.OriginPort},
		Private: true,
		Credential: &outbound.Credential{Query: "apikey", Value: func(context.Context) ([]byte, error) {
			return s.creds["apiKey"], nil
		}},
	}
}

func (s *SABnzbd) api(mode string, extra url.Values) *url.URL {
	query := url.Values{"mode": {mode}, "output": {"json"}}
	for key, values := range extra {
		query[key] = values
	}
	return &url.URL{Scheme: s.cfg.OriginScheme, Host: net.JoinHostPort(s.cfg.OriginHost, strconv.Itoa(s.cfg.OriginPort)), Path: "/api", RawQuery: query.Encode()}
}

// ErrSABRefused: SABnzbd answered HTTP 200 with status:false, no usable
// version, or no accepted NZB identity. It is a refusal, never a success.
var ErrSABRefused = errors.New("client: sabnzbd_refused")

func (s *SABnzbd) Test(ctx context.Context) error {
	response, err := s.http.Do(ctx, outbound.Op{
		Name:   "sabnzbd.version",
		Target: s.target(),
		Method: http.MethodGet,
		URL:    s.api("version", nil),
		Safe:   true,
	}, nil)
	if err != nil {
		return err
	}
	var parsed sabVersionResponse
	if err := json.Unmarshal([]byte(response.Body), &parsed); err != nil {
		return fmt.Errorf("client: sabnzbd version: %w", err)
	}
	if parsed.Version == "" || (parsed.Status != nil && !*parsed.Status) {
		return ErrSABRefused
	}
	return nil
}

type sabVersionResponse struct {
	Status  *bool  `json:"status"`
	Version string `json:"version"`
}

type sabAddResponse struct {
	Status bool     `json:"status"`
	NZOIDs []string `json:"nzo_ids"`
}

func (s *SABnzbd) Add(ctx context.Context, submission Submission, artifact Artifact) (ItemRef, error) {
	if submission.ClientID != s.cfg.ID || submission.Protocol != ProtocolUsenet || artifact.SizeBytes <= 0 || artifact.Open == nil {
		return ItemRef{}, ErrConfigField
	}
	body, contentType, err := multipartArtifact(ctx, artifact, "name", submission.Title+".nzb", "application/x-nzb", []formField{
		{name: "cat", value: s.cfg.Category},
	}, randomBoundary)
	if err != nil {
		return ItemRef{}, err
	}
	response, err := s.http.Do(ctx, outbound.Op{
		Name:        "sabnzbd.add",
		Target:      s.target(),
		Method:      http.MethodPost,
		URL:         s.api("addfile", nil),
		RequestBody: body,
		ContentType: contentType,
	}, nil)
	if err != nil {
		return ItemRef{}, err
	}
	var parsed sabAddResponse
	if err := json.Unmarshal([]byte(response.Body), &parsed); err != nil {
		return ItemRef{}, fmt.Errorf("client: sabnzbd add: %w", err)
	}
	if !parsed.Status || len(parsed.NZOIDs) == 0 || parsed.NZOIDs[0] == "" {
		return ItemRef{}, ErrSABRefused
	}
	return ItemRef{ClientID: s.cfg.ID, ItemID: parsed.NZOIDs[0]}, nil
}

type sabSlot struct {
	NZOID    string `json:"nzo_id"`
	Filename string `json:"filename"`
	MB       string `json:"mb"`
	Status   string `json:"status"`
}

type sabQueue struct {
	Queue struct {
		Slots []sabSlot `json:"slots"`
	} `json:"queue"`
}

func (s *SABnzbd) Sync(ctx context.Context) ([]SelectedMember, error) {
	response, err := s.http.Do(ctx, outbound.Op{
		Name:   "sabnzbd.queue",
		Target: s.target(),
		Method: http.MethodGet,
		URL:    s.api("queue", nil),
		Safe:   true,
	}, nil)
	if err != nil {
		return nil, err
	}
	var parsed sabQueue
	if err := json.Unmarshal([]byte(response.Body), &parsed); err != nil {
		return nil, fmt.Errorf("client: sabnzbd queue: %w", err)
	}
	members := make([]SelectedMember, 0, len(parsed.Queue.Slots))
	for _, slot := range parsed.Queue.Slots {
		megabytes, err := parseMegabytes(slot.MB)
		if err != nil {
			return nil, fmt.Errorf("client: sabnzbd queue slot %q: %w", slot.NZOID, err)
		}
		members = append(members, SelectedMember{ItemRef: ItemRef{ClientID: s.cfg.ID, ItemID: slot.NZOID}, Name: slot.Filename, SizeBytes: megabytes})
	}
	return members, nil
}

func (s *SABnzbd) Locate(ctx context.Context, ref ItemRef) (SelectedMember, error) {
	if ref.ClientID != s.cfg.ID || ref.ItemID == "" {
		return SelectedMember{}, ErrItemNotFound
	}
	members, err := s.Sync(ctx)
	if err != nil {
		return SelectedMember{}, err
	}
	for _, member := range members {
		if member.ItemID == ref.ItemID {
			return member, nil
		}
	}
	return SelectedMember{}, ErrItemNotFound
}

type sabRemoveResponse struct {
	Status bool     `json:"status"`
	NZOIDs []string `json:"nzo_ids"`
}

// Remove deletes exactly one queued job. SABnzbd answers status
// bool(removed) with the removed IDs; a refusal (status false, or the
// requested ID absent from the removed list) is ErrSABRefused, never a
// silent success. Bulk values ("all") are never sent from here.
func (s *SABnzbd) Remove(ctx context.Context, ref ItemRef) error {
	if ref.ClientID != s.cfg.ID || ref.ItemID == "" {
		return ErrItemNotFound
	}
	response, err := s.http.Do(ctx, outbound.Op{
		Name:   "sabnzbd.delete",
		Target: s.target(),
		Method: http.MethodPost,
		URL:    s.api("queue", url.Values{"name": {"delete"}, "value": {ref.ItemID}}),
	}, nil)
	if err != nil {
		return err
	}
	var parsed sabRemoveResponse
	if err := json.Unmarshal([]byte(response.Body), &parsed); err != nil {
		return fmt.Errorf("client: sabnzbd delete: %w", err)
	}
	if !parsed.Status || !slices.Contains(parsed.NZOIDs, ref.ItemID) {
		return ErrSABRefused
	}
	return nil
}

// ErrMalformedSize: a SABnzbd slot size is not a bounded non-negative
// megabyte count. It is refused rather than silently reported as zero.
var ErrMalformedSize = errors.New("client: sabnzbd malformed_size")

// parseMegabytes converts the queue's "MB" field to whole bytes. A negative,
// non-numeric or overflowing value is a typed error, never a silent zero.
func parseMegabytes(value string) (int64, error) {
	trimmed := strings.TrimSpace(strings.ToLower(value))
	trimmed = strings.TrimSpace(strings.TrimSuffix(trimmed, "mb"))
	if trimmed == "" {
		return 0, ErrMalformedSize
	}
	wholeText, fractionText, hasFraction := strings.Cut(trimmed, ".")
	if wholeText == "" || strings.Contains(fractionText, ".") {
		return 0, ErrMalformedSize
	}
	const mebibyte = int64(1024 * 1024)
	whole, err := strconv.ParseInt(wholeText, 10, 64)
	if err != nil || whole < 0 || whole > math.MaxInt64/mebibyte {
		return 0, ErrMalformedSize
	}
	bytes := whole * mebibyte
	if hasFraction && fractionText != "" {
		if len(fractionText) > 18 {
			return 0, ErrMalformedSize
		}
		fraction, err := strconv.ParseInt(fractionText, 10, 64)
		if err != nil || fraction < 0 || fraction > math.MaxInt64/mebibyte {
			return 0, ErrMalformedSize
		}
		scale := int64(1)
		for range len(fractionText) {
			scale *= 10
		}
		fractionBytes := fraction * mebibyte / scale
		if bytes > math.MaxInt64-fractionBytes {
			return 0, ErrMalformedSize
		}
		bytes += fractionBytes
	}
	return bytes, nil
}
