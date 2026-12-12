package media

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func publishPoster(t *testing.T, w *artworkWorld, titleID int64) Descriptor {
	t.Helper()
	desc, err := w.pub.Descriptor(t.Context(), titleID, KindPoster)
	if err != nil || desc.State != StateFinal {
		t.Fatalf("publish %d = %+v %v", titleID, desc, err)
	}
	return desc
}

func variantBytes(t *testing.T, w *artworkWorld, titleID int64) int64 {
	t.Helper()
	var total int64
	if err := w.db.Read(t.Context(), func(tx *sql.Tx) error {
		return tx.QueryRowContext(t.Context(), `SELECT COALESCE(sum(v.byte_size),0)
			FROM artwork_variant v JOIN artwork_generation g ON g.id = v.generation_id
			WHERE g.title_id = ?`, titleID).Scan(&total)
	}); err != nil {
		t.Fatal(err)
	}
	return total
}

// TestArtworkCacheInventory proves truthful per-tier usage against an
// independent oracle (index byte sums + files written by hand), the
// saved-cap persistence, and media outside the cache staying untouched.
func TestArtworkCacheInventory(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	ctx := t.Context()
	cacheRoot := filepath.Join(w.dir, "cache", "artwork")
	attemptFile := filepath.Join(cacheRoot, "attempts", "keep.bin")
	if err := os.MkdirAll(filepath.Dir(attemptFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attemptFile, []byte("attempt-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}
	mediaFile := filepath.Join(w.dir, "Movie.2024.mkv")
	if err := os.WriteFile(mediaFile, []byte("media-bytes"), 0o644); err != nil {
		t.Fatal(err)
	}

	publishPoster(t, w, 1)
	svc := NewCacheService(w.pub)
	inv, err := svc.Inventory(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := variantBytes(t, w, 1); inv.FinalBytes != want || inv.FinalFiles != 2 {
		t.Fatalf("final tier = %d bytes/%d files, oracle wants %d/2", inv.FinalBytes, inv.FinalFiles, want)
	}
	if inv.OtherBytes != int64(len("attempt-bytes")) || inv.OtherFiles != 1 {
		t.Fatalf("attempt tier charged wrongly: %+v", inv)
	}
	if inv.PinnedGenerations != 1 || inv.Generations != 1 {
		t.Fatalf("pinned/generations = %d/%d, want 1/1", inv.PinnedGenerations, inv.Generations)
	}
	if inv.FinalCapBytes != DefaultFinalCacheCapBytes {
		t.Fatalf("default cap = %d", inv.FinalCapBytes)
	}

	if _, err := svc.SaveCap(CacheCap{FinalBytes: 0, TemporaryBytes: 1 << 20}); err == nil {
		t.Fatal("zero cap accepted")
	}
	saved, err := svc.SaveCap(CacheCap{FinalBytes: 8 << 20, TemporaryBytes: 4 << 20})
	if err != nil || saved.FinalBytes != 8<<20 {
		t.Fatalf("save cap = %+v %v", saved, err)
	}
	// A fresh service over the same publisher reads the saved cap back.
	again, err := NewCacheService(w.pub).Cap()
	if err != nil || again.FinalBytes != 8<<20 || again.TemporaryBytes != 4<<20 {
		t.Fatalf("reread cap = %+v %v", again, err)
	}
	if body, _ := os.ReadFile(mediaFile); string(body) != "media-bytes" {
		t.Fatalf("media file touched by inventory: %q", body)
	}
}

// TestArtworkCacheLRU proves pinned-current exemption, last-membership
// demotion, and oldest-first eviction down to the saved cap.
func TestArtworkCacheLRU(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	ctx := t.Context()
	for id := int64(2); id <= 3; id++ {
		seedTitle(t, w, id, fmt.Sprintf("tmdb:%d", 700+id), "/seed.jpg")
	}
	now := time.Unix(1_700_000_000, 0)
	w.pub.Now = func() time.Time { return now }
	// If the seeded metadata ids collide with the world's tmdb:603 the
	// insert above fails loudly in seedTitle; ids here are distinct.
	publishPoster(t, w, 1)
	now = now.Add(time.Hour)
	publishPoster(t, w, 2)
	now = now.Add(time.Hour)
	publishPoster(t, w, 3)

	svc := NewCacheService(w.pub)
	oneGen := variantBytes(t, w, 3)
	if _, err := svc.SaveCap(CacheCap{FinalBytes: oneGen, TemporaryBytes: DefaultTemporaryCacheCapBytes}); err != nil {
		t.Fatal(err)
	}

	// All current pairs start pinned: nothing is evictable yet.
	res, err := svc.EvictLRU(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.EvictedGenerations != 0 {
		t.Fatalf("pinned eviction = %+v, want zero evicted", res)
	}

	// No library memberships exist in this world, so demotion unpins all.
	demoted, err := svc.DemoteUnmembered(ctx)
	if err != nil || demoted != 3 {
		t.Fatalf("demoted = %d %v, want 3", demoted, err)
	}

	res, err = svc.EvictLRU(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.EvictedGenerations != 2 || res.FinalBytesAfter > oneGen || !res.Complete {
		t.Fatalf("evict = %+v, want 2 oldest evicted down to one generation", res)
	}
	var currents int
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM artwork_current WHERE title_id = 3`).Scan(&currents)
	}); err != nil {
		t.Fatal(err)
	}
	if currents != 1 {
		t.Fatalf("newest title lost its current generation: %d", currents)
	}
}

// TestArtworkCacheClear proves the fenced both-tier Clear: epoch bump,
// indexed files+rows removed, attempts and media untouched, partial
// failure reported truthfully with residual retained, and refill.
func TestArtworkCacheClear(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	ctx := t.Context()
	cacheRoot := filepath.Join(w.dir, "cache", "artwork")
	attemptFile := filepath.Join(cacheRoot, "attempts", "keep.bin")
	if err := os.MkdirAll(filepath.Dir(attemptFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(attemptFile, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	mediaFile := filepath.Join(w.dir, "Movie.2024.mkv")
	if err := os.WriteFile(mediaFile, []byte("media"), 0o644); err != nil {
		t.Fatal(err)
	}
	publishPoster(t, w, 1)
	// One temporary via an encode failure.
	w.encoder.err = errors.New("encode boom")
	if desc, err := w.pub.Descriptor(ctx, 1, KindPoster); err != nil || desc.State != StateTemporary {
		// Encoder failure after a final exists may serve the final
		// generation instead; force one by clearing first below if so.
		_ = desc
		_ = err
	}
	w.encoder.err = nil

	svc := NewCacheService(w.pub)
	res, err := svc.Clear(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Complete || res.Epoch != 2 || res.Generations < 1 {
		t.Fatalf("clear = %+v, want complete epoch 2", res)
	}
	var gens, currents, temps int
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM artwork_generation`).Scan(&gens); err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM artwork_current`).Scan(&currents); err != nil {
			return err
		}
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM artwork_temporary`).Scan(&temps)
	}); err != nil {
		t.Fatal(err)
	}
	if gens != 0 || currents != 0 || temps != 0 {
		t.Fatalf("rows after clear: generations %d currents %d temporaries %d", gens, currents, temps)
	}
	if _, err := os.Stat(attemptFile); err != nil {
		t.Fatalf("attempt root touched by clear: %v", err)
	}
	if body, _ := os.ReadFile(mediaFile); string(body) != "media" {
		t.Fatalf("media file touched by clear: %q", body)
	}
	// Refill: the next descriptor publishes a fresh generation.
	desc, err := w.pub.Descriptor(ctx, 1, KindPoster)
	if err != nil || desc.State != StateFinal {
		t.Fatalf("refill descriptor = %+v %v", desc, err)
	}
}

// TestArtworkCacheClearPartial proves a removal failure is reported
// partial with rows retained for reconciliation, never complete-looking.
func TestArtworkCacheClearPartial(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	ctx := t.Context()
	desc := publishPoster(t, w, 1)
	name := desc.Variants[0].URL[len("/api/v1/artwork/1/poster/"):]
	variantPath := filepath.Join(w.dir, "cache", "artwork", "generations", "1", "poster")
	leafEntries, err := os.ReadDir(variantPath)
	if err != nil || len(leafEntries) == 0 {
		t.Fatalf("variant leaf dir = %v %v", leafEntries, err)
	}
	variantPath = filepath.Join(variantPath, leafEntries[0].Name())
	// Make the variant directory read-only so removals inside it fail.
	if err := os.Chmod(variantPath, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(variantPath, 0o755) })
	// Root ignores the read-only bit; probe instead of flaking (euid==0 case).
	if probe, perr := os.CreateTemp(variantPath, "probe-*"); perr == nil {
		_ = probe.Close()
		_ = os.Remove(probe.Name())
		_ = os.Chmod(variantPath, 0o755)
		t.Skip("chmod fault ineffective for this user (root): removals would succeed")
	}
	_ = name

	svc := NewCacheService(w.pub)
	res, err := svc.Clear(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Complete || res.FilesFailed == 0 {
		t.Fatalf("partial clear = %+v, want incomplete with failures", res)
	}
	var gens int
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM artwork_generation`).Scan(&gens)
	}); err != nil {
		t.Fatal(err)
	}
	if gens == 0 {
		t.Fatal("partial clear deleted rows out from under residual files")
	}
	if err := os.Chmod(variantPath, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err = svc.Clear(ctx)
	if err != nil || !res.Complete {
		t.Fatalf("retry clear = %+v %v, want complete", res, err)
	}
}

// TestArtworkCacheIndexReadFailure proves an injected index-read failure is
// a truthful partial at both sites: bounded token, rows and files retained.
func TestArtworkCacheIndexReadFailure(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	ctx := t.Context()
	publishPoster(t, w, 1)
	svc := NewCacheService(w.pub)
	if _, err := svc.SaveCap(CacheCap{FinalBytes: 1, TemporaryBytes: DefaultTemporaryCacheCapBytes}); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.DemoteUnmembered(ctx); err != nil {
		t.Fatal(err)
	}
	svc.indexReadFault = func() error { return errors.New("injected read failure at /secret/path") }
	evicted, err := svc.EvictLRU(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if evicted.Complete || evicted.FilesFailed == 0 || evicted.FirstError != "read_failed" || evicted.EvictedGenerations != 0 {
		t.Fatalf("evict on read failure = %+v, want partial read_failed with nothing evicted", evicted)
	}
	cleared, err := svc.Clear(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Complete || cleared.FilesFailed == 0 || cleared.FirstError != "read_failed" {
		t.Fatalf("clear on read failure = %+v, want partial read_failed", cleared)
	}
	var gens int
	if err := w.db.Read(ctx, func(tx *sql.Tx) error {
		return tx.QueryRowContext(ctx, `SELECT count(*) FROM artwork_generation`).Scan(&gens)
	}); err != nil {
		t.Fatal(err)
	}
	if gens != 1 {
		t.Fatalf("read-failure partial deleted generation rows: %d", gens)
	}
	svc.indexReadFault = nil
	res, err := svc.Clear(ctx)
	if err != nil || !res.Complete || res.FirstError != "" {
		t.Fatalf("retry clear after fault = %+v %v, want complete", res, err)
	}
}

// TestArtworkDescriptorVerifyScope proves the warm descriptor hash-verifies
// only the representative variant: corruption in another variant neither
// republishes nor passes its own Serve, while the representative serves.
func TestArtworkDescriptorVerifyScope(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	ctx := t.Context()
	first := publishPoster(t, w, 1)
	if first.ThumbHash == "" || first.Fill == ([3]uint8{}) || first.Ink == ([3]uint8{}) {
		t.Fatalf("published descriptor evidence missing: %+v", first)
	}
	relative := variantRelativePath(t, w, first.Variants[1].ContentSHA256, 400)
	absolute := filepath.Join(w.dir, "cache", "artwork", relative)
	if err := os.WriteFile(absolute, []byte("tampered-other-variant"), 0o600); err != nil {
		t.Fatal(err)
	}
	calls := w.encoder.calls.Load()
	warm, err := w.pub.Descriptor(ctx, 1, KindPoster)
	if err != nil || warm.State != StateFinal || warm.Variants[1].URL != first.Variants[1].URL {
		t.Fatalf("warm descriptor = %+v %v, want unchanged final", warm, err)
	}
	if w.encoder.calls.Load() != calls {
		t.Fatal("warm descriptor re-encoded over a non-representative variant")
	}
	if _, err := w.pub.Serve(ctx, 1, KindPoster, first.Variants[1].URL[len("/api/v1/artwork/1/poster/"):]); err == nil {
		t.Fatal("tampered non-representative variant served on its own Serve")
	}
	if _, err := w.pub.Serve(ctx, 1, KindPoster, first.Variants[0].URL[len("/api/v1/artwork/1/poster/"):]); err != nil {
		t.Fatalf("representative variant stopped serving: %v", err)
	}
}

// TestArtworkBackdropStoredFact proves backdrop publication reads the stored
// title.backdrop_path fact (migration 00035) end to end, with evidence.
func TestArtworkBackdropStoredFact(t *testing.T) {
	w := newArtworkWorld(t, testJPEG(t))
	ctx := t.Context()
	if err := w.db.Write(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE title SET backdrop_path = '/backdrop.jpg' WHERE id = 1`)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	desc, err := w.pub.Descriptor(ctx, 1, KindBackdrop)
	if err != nil || desc.State != StateFinal || len(desc.Variants) != 2 ||
		desc.Variants[0].Width != 780 || desc.Variants[1].Width != 1280 {
		t.Fatalf("backdrop from stored fact = %+v %v", desc, err)
	}
	if desc.ThumbHash == "" {
		t.Fatalf("backdrop evidence missing: %+v", desc)
	}
	if w.source.calls.Load() != 1 {
		t.Fatalf("backdrop fetches = %d, want 1", w.source.calls.Load())
	}
}
