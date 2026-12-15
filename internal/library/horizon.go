package library

import (
	"errors"
	"fmt"
	"time"
)

// Horizon buckets. A historical rehearsal partitions explicit current
// inventory against an older backup: only work the backup could have
// observed is checked, retired work is excluded and never revived, and
// everything newer, omitted or stale stays unknown and retained.
const (
	HorizonChecked  = "checked"
	HorizonExcluded = "excluded"
	HorizonUnknown  = "unknown"
)

// Horizon item kinds an inventory may name. The kind never grants
// authority: it only records what sort of newer work was observed.
const (
	HorizonKindDownload        = "download"
	HorizonKindReplacement     = "replacement"
	HorizonKindBin             = "bin"
	HorizonKindRoot            = "root"
	HorizonKindPending         = "pending"
	HorizonKindRetired         = "retired"
	HorizonKindOmittedEndpoint = "omitted_endpoint"
	HorizonKindUnknownClient   = "unknown_client"
	HorizonKindRequest         = "request"
)

var ErrHorizonInvalid = errors.New("library: horizon_invalid")

// MaxHorizonItems bounds one explicit inventory. A larger world is
// inventoried in pages by its owner, never silently truncated here.
const MaxHorizonItems = 10000

// HorizonItem is one explicit current-inventory observation. FirstSeenAt
// is when the work first appeared in current state; ObservedAt is when
// the inventory observed it. Retired marks work the current world has
// withdrawn; Omitted marks an endpoint the older backup's configuration
// cannot name at all; Stale marks an observation older than the work's
// own last change, so the backup cannot vouch for it.
type HorizonItem struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	FirstSeenAt time.Time `json:"firstSeenAt"`
	ObservedAt  time.Time `json:"observedAt"`
	Retired     bool      `json:"retired,omitempty"`
	Omitted     bool      `json:"omitted,omitempty"`
	Stale       bool      `json:"stale,omitempty"`
}

// HorizonInput is the explicit inventory a rehearsal classifies. Nothing
// is discovered: BackupTakenAt is the instant the older backup was taken,
// supplied by the operator from the backup's own record, and CheckedAt
// is when this classification ran.
type HorizonInput struct {
	BackupTakenAt time.Time     `json:"backupTakenAt"`
	CheckedAt     time.Time     `json:"checkedAt"`
	Items         []HorizonItem `json:"items"`
}

// ClassifiedHorizonItem is one inventory item with its bucket and the
// reason code that placed it there.
type ClassifiedHorizonItem struct {
	ID          string    `json:"id"`
	Kind        string    `json:"kind"`
	Bucket      string    `json:"bucket"`
	ReasonCode  string    `json:"reasonCode"`
	FirstSeenAt time.Time `json:"firstSeenAt"`
	ObservedAt  time.Time `json:"observedAt"`
}

// HorizonReport is the dated classification. Unknown is retained work,
// never a success: an unknown newer download, replacement, bin entry,
// root, pending item or client still needs review and is never counted
// as checked against the older backup.
type HorizonReport struct {
	BackupTakenAt time.Time               `json:"backupTakenAt"`
	CheckedAt     time.Time               `json:"checkedAt"`
	Checked       []ClassifiedHorizonItem `json:"checked"`
	Excluded      []ClassifiedHorizonItem `json:"excluded"`
	Unknown       []ClassifiedHorizonItem `json:"unknown"`
}

func horizonKindValid(kind string) bool {
	switch kind {
	case HorizonKindDownload, HorizonKindReplacement, HorizonKindBin,
		HorizonKindRoot, HorizonKindPending, HorizonKindRetired,
		HorizonKindOmittedEndpoint, HorizonKindUnknownClient, HorizonKindRequest:
		return true
	}
	return false
}

// ClassifyHorizon partitions one explicit inventory against the backup
// instant. Rules, in order: retired work is excluded; omitted endpoints
// and stale observations are unknown; work first seen after the backup
// was taken is unknown (the older backup never observed it); only work
// the backup could have observed is checked. An invalid inventory
// refuses whole: no partial partition is ever returned as a verdict.
func ClassifyHorizon(in HorizonInput) (HorizonReport, error) {
	out := HorizonReport{
		BackupTakenAt: in.BackupTakenAt.UTC(),
		CheckedAt:     in.CheckedAt.UTC(),
		Checked:       []ClassifiedHorizonItem{},
		Excluded:      []ClassifiedHorizonItem{},
		Unknown:       []ClassifiedHorizonItem{},
	}
	if in.BackupTakenAt.IsZero() || in.CheckedAt.IsZero() {
		return out, fmt.Errorf("%w: backup_taken_at and checked_at are required", ErrHorizonInvalid)
	}
	if len(in.Items) > MaxHorizonItems {
		return out, fmt.Errorf("%w: inventory_exceeds_%d_items", ErrHorizonInvalid, MaxHorizonItems)
	}
	seen := make(map[string]bool, len(in.Items))
	for _, item := range in.Items {
		if item.ID == "" || !horizonKindValid(item.Kind) {
			return out, fmt.Errorf("%w: item id and known kind are required", ErrHorizonInvalid)
		}
		if seen[item.ID] {
			return out, fmt.Errorf("%w: duplicate_item_id", ErrHorizonInvalid)
		}
		seen[item.ID] = true
		if item.FirstSeenAt.IsZero() || item.ObservedAt.IsZero() || item.ObservedAt.Before(item.FirstSeenAt) {
			return out, fmt.Errorf("%w: item_instants_invalid", ErrHorizonInvalid)
		}
		classified := ClassifiedHorizonItem{
			ID: item.ID, Kind: item.Kind,
			FirstSeenAt: item.FirstSeenAt.UTC(), ObservedAt: item.ObservedAt.UTC(),
		}
		switch {
		case item.Retired || item.Kind == HorizonKindRetired:
			classified.Bucket, classified.ReasonCode = HorizonExcluded, "retired"
			out.Excluded = append(out.Excluded, classified)
		case item.Omitted || item.Kind == HorizonKindOmittedEndpoint:
			classified.Bucket, classified.ReasonCode = HorizonUnknown, "omitted_from_backup"
			out.Unknown = append(out.Unknown, classified)
		case item.Stale:
			classified.Bucket, classified.ReasonCode = HorizonUnknown, "stale_observation"
			out.Unknown = append(out.Unknown, classified)
		case item.FirstSeenAt.After(in.BackupTakenAt):
			classified.Bucket, classified.ReasonCode = HorizonUnknown, "newer_than_backup"
			out.Unknown = append(out.Unknown, classified)
		default:
			classified.Bucket, classified.ReasonCode = HorizonChecked, "covered_by_backup"
			out.Checked = append(out.Checked, classified)
		}
	}
	return out, nil
}
