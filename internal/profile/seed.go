// Package profile owns the canonical quality profiles: their accepted seed
// names, the ordered quality facts each profile holds, and the reference a
// library slot uses without duplicating profile values.
package profile

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

// ErrProfileNotFound: the requested profile name is not one of the installed
// profiles.
var ErrProfileNotFound = errors.New("profile_not_found")

// ErrProfileInvalid: an edit names a fact the profile does not own, such as a
// cutoff outside its ordered items or a negative size bound.
var ErrProfileInvalid = errors.New("profile_invalid")

// Reference is the profile identity and revision a slot or projection carries.
// It names the profile; it never copies its quality facts.
type Reference struct {
	ID       int64
	Revision int64
	Name     string
}

// Item is one ordered quality fact of a profile.
type Item struct {
	Quality           string
	Position          int64
	Allowed           bool
	CustomFormatScore int32
}

// Profile is one editable quality profile.
type Profile struct {
	ID         int64
	Name       string
	Cutoff     string
	SizeMinMiB int64
	SizeMaxMiB *int64
	Revision   int64
	Items      []Item
}

// Patch is the profile edit surface: ordered qualities, cutoff and size bounds.
// A name is not patchable, so no edit can rename or create a profile.
type Patch struct {
	ExpectedRevision int64
	Cutoff           string
	SizeMinMiB       int64
	SizeMaxMiB       *int64
	Items            []Item
}

// canonicalQualities is the one ordered name list: the migration seeds these
// positions, the restored profile reuses them, and an edit may name no other.
var canonicalQualities = []string{
	"sdtv", "dvd", "web-rip-480p", "web-dl-480p", "bluray-480p", "hdtv-720p",
	"web-rip-720p", "web-dl-720p", "bluray-720p", "hdtv-1080p", "web-rip-1080p",
	"web-dl-1080p", "bluray-1080p", "remux-1080p", "hdtv-2160p", "web-rip-2160p",
	"web-dl-2160p", "bluray-2160p", "remux-2160p",
}

type seedProfile struct {
	name         string
	cutoff       string
	sizeMinMiB   int64
	sizeMaxMiB   *int64
	allowedFirst int64 // 1-based inclusive position band
	allowedLast  int64
}

// The accepted profiles. Their order is low to high, so a later position is the
// more preferred quality. The allowed band matches migration 00012 exactly.
var seedProfiles = []seedProfile{
	{name: "any", cutoff: "bluray-720p", allowedFirst: 1, allowedLast: 19},
	{name: "HD-1080p", cutoff: "bluray-1080p", sizeMinMiB: 500, sizeMaxMiB: ptr(int64(20000)), allowedFirst: 10, allowedLast: 19},
	{name: "HD-720p/SD", cutoff: "bluray-720p", sizeMinMiB: 200, sizeMaxMiB: ptr(int64(8000)), allowedFirst: 1, allowedLast: 9},
}

func (s seedProfile) allows(position int64) bool {
	return position >= s.allowedFirst && position <= s.allowedLast
}

func ptr[T any](v T) *T { return &v }

// Seed persists every accepted profile that is absent, and preserves every
// profile that already exists, including its edited order, cutoff and sizes.
// The caller owns the transaction.
func Seed(ctx context.Context, tx *sql.Tx) error {
	q := storedb.New(tx)
	now := time.Now().UTC().Unix()
	for _, seed := range seedProfiles {
		if _, err := q.GetProfile(ctx, seed.name); err == nil {
			continue
		} else if !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("profile: seed %s: %w", seed.name, err)
		}
		id, err := q.InsertProfile(ctx, storedb.InsertProfileParams{
			Name:       seed.name,
			Cutoff:     seed.cutoff,
			SizeMinMib: seed.sizeMinMiB,
			SizeMaxMib: nullable(seed.sizeMaxMiB),
			CreatedAt:  now,
			UpdatedAt:  now,
		})
		if err != nil {
			return fmt.Errorf("profile: seed %s: %w", seed.name, err)
		}
		for i, quality := range canonicalQualities {
			position := int64(i + 1)
			if err := q.InsertProfileQuality(ctx, storedb.InsertProfileQualityParams{
				ProfileID: id,
				Position:  position,
				Quality:   quality,
				Allowed:   boolInt(seed.allows(position)),
			}); err != nil {
				return fmt.Errorf("profile: seed %s: %w", seed.name, err)
			}
		}
	}
	return nil
}

// ReadReference resolves a profile name to the identity and revision a slot
// carries. It reads no quality fact.
func ReadReference(ctx context.Context, tx *sql.Tx, name string) (Reference, error) {
	row, err := storedb.New(tx).GetProfile(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return Reference{}, ErrProfileNotFound
	}
	if err != nil {
		return Reference{}, fmt.Errorf("profile: read reference %s: %w", name, err)
	}
	return Reference{ID: row.ID, Revision: row.Revision, Name: row.Name}, nil
}

// Read returns one profile with its ordered quality facts.
func Read(ctx context.Context, tx *sql.Tx, name string) (Profile, error) {
	row, err := storedb.New(tx).GetProfile(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return Profile{}, ErrProfileNotFound
	}
	if err != nil {
		return Profile{}, fmt.Errorf("profile: read %s: %w", name, err)
	}
	items, err := storedb.New(tx).GetProfileQuality(ctx, row.ID)
	if err != nil {
		return Profile{}, fmt.Errorf("profile: read %s: %w", name, err)
	}
	return profileOf(row, items), nil
}

// List returns every profile ordered by its stable id.
func List(ctx context.Context, tx *sql.Tx) ([]Profile, error) {
	q := storedb.New(tx)
	rows, err := q.ListProfiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("profile: list: %w", err)
	}
	profiles := make([]Profile, 0, len(rows))
	for _, row := range rows {
		items, err := q.GetProfileQuality(ctx, row.ID)
		if err != nil {
			return nil, fmt.Errorf("profile: list %s: %w", row.Name, err)
		}
		profiles = append(profiles, profileOf(row, items))
	}
	return profiles, nil
}

// Update applies one profile edit under its expected revision. It changes only
// the ordered qualities, cutoff and size bounds. The caller owns the
// transaction, so a failed item write rolls the profile row back with it.
func Update(ctx context.Context, tx *sql.Tx, name string, patch Patch) (Profile, error) {
	if patch.ExpectedRevision < 1 {
		return Profile{}, ErrProfileInvalid
	}
	if err := validate(patch); err != nil {
		return Profile{}, err
	}
	q := storedb.New(tx)
	row, err := q.UpdateProfile(ctx, storedb.UpdateProfileParams{
		Cutoff:     patch.Cutoff,
		SizeMinMib: patch.SizeMinMiB,
		SizeMaxMib: nullable(patch.SizeMaxMiB),
		UpdatedAt:  time.Now().UTC().Unix(),
		Name:       name,
		Revision:   patch.ExpectedRevision,
	})
	if errors.Is(err, sql.ErrNoRows) {
		if _, readErr := q.GetProfile(ctx, name); errors.Is(readErr, sql.ErrNoRows) {
			return Profile{}, ErrProfileNotFound
		}
		return Profile{}, &RevisionConflict{Name: name}
	}
	if err != nil {
		return Profile{}, fmt.Errorf("profile: update %s: %w", name, err)
	}
	if err := q.DeleteProfileQuality(ctx, row.ID); err != nil {
		return Profile{}, fmt.Errorf("profile: update %s: %w", name, err)
	}
	for i, item := range patch.Items {
		if err := q.InsertProfileQuality(ctx, storedb.InsertProfileQualityParams{
			ProfileID:         row.ID,
			Position:          int64(i + 1),
			Quality:           item.Quality,
			Allowed:           boolInt(item.Allowed),
			CustomFormatScore: int64(item.CustomFormatScore),
		}); err != nil {
			return Profile{}, fmt.Errorf("profile: update %s: %w", name, err)
		}
	}
	return Read(ctx, tx, name)
}

// RevisionConflict: the profile changed after the caller read it.
type RevisionConflict struct{ Name string }

func (e *RevisionConflict) Error() string { return "revision_conflict: " + e.Name }

func validate(patch Patch) error {
	if len(patch.Items) == 0 || len(patch.Items) > 500 {
		return ErrProfileInvalid
	}
	if patch.SizeMinMiB < 0 || (patch.SizeMaxMiB != nil && *patch.SizeMaxMiB < patch.SizeMinMiB) {
		return ErrProfileInvalid
	}
	seen := make(map[string]bool, len(patch.Items))
	cutoff := false
	for _, item := range patch.Items {
		if !canonicalQuality(item.Quality) || seen[item.Quality] || item.CustomFormatScore != 0 {
			return ErrProfileInvalid
		}
		seen[item.Quality] = true
		if item.Quality == patch.Cutoff {
			cutoff = true
		}
	}
	if !cutoff {
		return ErrProfileInvalid
	}
	return nil
}

func profileOf(row storedb.Profile, items []storedb.ProfileQuality) Profile {
	p := Profile{
		ID:         row.ID,
		Name:       row.Name,
		Cutoff:     row.Cutoff,
		SizeMinMiB: row.SizeMinMib,
		Revision:   row.Revision,
		Items:      make([]Item, 0, len(items)),
	}
	if row.SizeMaxMib.Valid {
		p.SizeMaxMiB = &row.SizeMaxMib.Int64
	}
	for _, item := range items {
		p.Items = append(p.Items, Item{
			Quality:           item.Quality,
			Position:          item.Position,
			Allowed:           item.Allowed != 0,
			CustomFormatScore: int32(item.CustomFormatScore),
		})
	}
	return p
}

func canonicalQuality(name string) bool {
	return slices.Contains(canonicalQualities, name)
}

func nullable(v *int64) sql.NullInt64 {
	if v == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *v, Valid: true}
}

func boolInt(v bool) int64 {
	if v {
		return 1
	}
	return 0
}
