package onboarding

import (
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/files"
)

// CapacityState is what one producer transfer preview means for waiting
// demand right now. Only sufficient may proceed to a transfer; every
// other state keeps the demand and changes nothing.
type CapacityState string

const (
	CapacitySufficient CapacityState = "sufficient"
	CapacityWaiting    CapacityState = "waiting"
	CapacityRefused    CapacityState = "refused"
	CapacityStale      CapacityState = "stale"
	CapacityUnknown    CapacityState = "unknown"
)

// TransferEvidence is the onboarding projection of one original
// CapacityRequirement (files.TransferPreview): the producer's actual
// mode and mandatory charge carried verbatim, never recalculated here.
// FreeBytes stays nil when the producer could not say — unknown is
// never presented as zero or as sufficient.
type TransferEvidence struct {
	State             CapacityState `json:"state"`
	Mode              string        `json:"mode"`
	RequestedMode     string        `json:"requestedMode"`
	HardlinkOnly      bool          `json:"hardlinkOnly"`
	Reason            string        `json:"reason,omitempty"`
	SizeBytes         int64         `json:"sizeBytes"`
	RequiredBytes     int64         `json:"requiredBytes"`
	FreeBytes         *int64        `json:"freeBytes,omitempty"`
	Sufficient        bool          `json:"sufficient"`
	SufficientKnown   bool          `json:"sufficientKnown"`
	HardlinkSupported bool          `json:"hardlinkSupported"`
	ObservedAt        int64         `json:"observedAt"`
	RootDigest        string        `json:"rootDigest,omitempty"`
	// DemandPreserved is true whenever this evidence does not admit a
	// transfer: the waiting demand and its originals stay exactly as
	// they were, and a later change re-admits before any effect.
	DemandPreserved bool `json:"demandPreserved"`
}

// ProjectCapacity converts one producer preview into transfer evidence.
// It performs no capacity arithmetic of its own: mode, charge, free
// space and sufficiency are the producer's facts, carried unchanged.
// Only freshness is judged here — an aged preview, or one taken under a
// root identity that has since changed, reads stale and must be
// re-admitted before any effect, however sufficient it once was.
func ProjectCapacity(p files.TransferPreview, now time.Time) TransferEvidence {
	ev := TransferEvidence{
		Mode: p.Mode, RequestedMode: p.RequestedMode, HardlinkOnly: p.HardlinkOnly,
		Reason: p.Reason, SizeBytes: p.SizeBytes, RequiredBytes: p.RequiredBytes,
		FreeBytes: p.FreeBytes, Sufficient: p.Sufficient, SufficientKnown: p.SufficientKnown,
		HardlinkSupported: p.HardlinkSupported, ObservedAt: p.ObservedAt,
		RootDigest: p.RootDigest, DemandPreserved: true,
	}
	switch {
	case p.Mode == "" && p.ObservedAt == 0:
		ev.State = CapacityUnknown
	case p.Reason == "root_changed":
		ev.State = CapacityStale
	case p.ObservedAt <= 0 || now.Unix()-p.ObservedAt < 0 || now.Sub(time.Unix(p.ObservedAt, 0)) > RouteFreshnessWindow:
		ev.State = CapacityStale
	case p.Mode != files.TransferNone && p.Sufficient:
		ev.State = CapacitySufficient
		ev.DemandPreserved = false
	case p.Reason == "insufficient_capacity" || p.Reason == "capacity_unknown":
		ev.State = CapacityWaiting
	case p.Mode == files.TransferNone:
		ev.State = CapacityRefused
	default:
		ev.State = CapacityUnknown
	}
	return ev
}
