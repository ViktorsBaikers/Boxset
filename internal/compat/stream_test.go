package compat_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/compat"
	"github.com/ViktorsBaikers/Boxset/internal/compat/signalr"
	storedb "github.com/ViktorsBaikers/Boxset/internal/store/db"
)

func streamAuthority(userID, keyID int64) compat.Authority {
	return compat.Authority{
		UserID: userID, KeyID: keyID, Role: "admin", Scope: "admin",
		Rights: []string{"library:read", "library:manage"},
	}
}

func TestCompatAC014LiveMediaStream(t *testing.T) {
	reg := compat.NewStreamRegistry(nil)
	snapshot := reg.Sequence()
	slow, err := reg.Admit(t.Context(), streamAuthority(1, 7), snapshot)
	if err != nil {
		t.Fatal(err)
	}
	live, err := reg.Admit(t.Context(), streamAuthority(2, 8), snapshot)
	if err != nil {
		t.Fatal(err)
	}
	// Committed payloads arrive in publish sequence order.
	for _, n := range []int{1, 2, 3} {
		delivered, err := reg.PublishCommitted([]byte(`{"n":` + string(rune('0'+n)) + `}`))
		if err != nil {
			t.Fatal(err)
		}
		if delivered != 2 {
			t.Fatalf("publish %d delivered %d, want 2", n, delivered)
		}
	}
	if got := signalr.ReplayAfter(slow.SnapshotSeq(), nil); len(got) != 0 {
		t.Fatalf("empty replay = %v", got)
	}
	for wantSeq := int64(1); wantSeq <= 3; wantSeq++ {
		msg, ok := live.Recv(t.Context())
		if !ok {
			t.Fatalf("live stream closed before seq %d (reason %q)", wantSeq, live.Reason())
		}
		if msg.Seq != wantSeq || !strings.HasSuffix(string(msg.Frame), "\x1e") {
			t.Fatalf("frame = seq %d %q, want seq %d JSON+0x1E", msg.Seq, msg.Frame, wantSeq)
		}
	}
	// Stalled consumer: slow never reads, so its bounded queue
	// fills and it closes overflow while live keeps receiving.
	for i := range compat.MaxQueuedFrames {
		if _, err := reg.PublishCommitted([]byte(`{"n":9}`)); err != nil {
			t.Fatal(err)
		}
		if _, ok := live.Recv(t.Context()); !ok {
			t.Fatalf("live stream closed at fill %d (reason %q)", i, live.Reason())
		}
	}
	select {
	case <-slow.Done():
	default:
		t.Fatal("stalled consumer still open after its queue filled")
	}
	if slow.Reason() != "overflow" {
		t.Fatalf("stalled reason = %q, want overflow", slow.Reason())
	}
	// Invalid payloads deliver nothing and consume no sequence.
	before := reg.Sequence()
	if _, err := reg.PublishCommitted([]byte("nope")); err == nil {
		t.Fatal("invalid payload published")
	}
	if reg.Sequence() != before {
		t.Fatalf("sequence advanced on invalid payload: %d -> %d", before, reg.Sequence())
	}
}

func TestCompatAC015StreamRevocationDrain(t *testing.T) {
	revokedKey := int64(0) // set to 8 below, before revalidation
	check := func(_ context.Context, a compat.Authority) (compat.Authority, error) {
		if a.KeyID == revokedKey {
			return compat.Authority{}, compat.ErrCompatKeyInvalid
		}
		return a, nil
	}
	reg := compat.NewStreamRegistry(check)
	victim, err := reg.Admit(t.Context(), streamAuthority(1, 7), 0)
	if err != nil {
		t.Fatal(err)
	}
	other, err := reg.Admit(t.Context(), streamAuthority(2, 8), 0)
	if err != nil {
		t.Fatal(err)
	}
	// Key-id revoke closes only that key's streams, explicitly.
	if closed := reg.RevokeKey(7); closed != 1 {
		t.Fatalf("RevokeKey closed %d, want 1", closed)
	}
	select {
	case <-victim.Done():
	default:
		t.Fatal("revoked stream still open")
	}
	if victim.Reason() != "revoked" {
		t.Fatalf("revoked reason = %q", victim.Reason())
	}
	// The unrelated stream still receives committed frames.
	if _, err := reg.PublishCommitted([]byte(`{"n":1}`)); err != nil {
		t.Fatal(err)
	}
	if msg, ok := other.Recv(t.Context()); !ok || msg.Seq != 1 {
		t.Fatalf("unrelated stream frame = %+v ok=%v, want seq 1", msg, ok)
	}
	// Current-authority revalidation: narrowing the check closes
	// the stream before another frame can be delivered.
	revokedKey = 8
	if revalidated := reg.RevalidateAll(t.Context()); revalidated != 1 {
		t.Fatalf("RevalidateAll revoked %d, want 1", revalidated)
	}
	select {
	case <-other.Done():
	default:
		t.Fatal("revalidation-failed stream still open")
	}
	if other.Reason() != "revoked" {
		t.Fatalf("revalidated reason = %q", other.Reason())
	}
	// Drain closes explicitly, refuses new admissions and any
	// post-drain publication; a second drain is a no-op.
	reg2 := compat.NewStreamRegistry(nil)
	conn, err := reg2.Admit(t.Context(), streamAuthority(3, 9), 0)
	if err != nil {
		t.Fatal(err)
	}
	if closed := reg2.Drain(); closed != 1 {
		t.Fatalf("Drain closed %d, want 1", closed)
	}
	select {
	case <-conn.Done():
	default:
		t.Fatal("drained stream still open")
	}
	if conn.Reason() != "drain" {
		t.Fatalf("drain reason = %q", conn.Reason())
	}
	if _, err := reg2.Admit(t.Context(), streamAuthority(3, 9), 0); !errors.Is(err, compat.ErrStreamDraining) {
		t.Fatalf("admit after drain err = %v, want draining", err)
	}
	if _, err := reg2.PublishCommitted([]byte(`{"n":1}`)); !errors.Is(err, compat.ErrStreamDraining) {
		t.Fatalf("publish after drain err = %v, want draining", err)
	}
	if closed := reg2.Drain(); closed != 0 {
		t.Fatalf("second Drain closed %d, want 0", closed)
	}
	// An authority naming neither user nor key never admits.
	if _, err := compat.NewStreamRegistry(nil).Admit(t.Context(), compat.Authority{}, 0); !errors.Is(err, compat.ErrCompatForbidden) {
		t.Fatalf("empty authority admit err = %v, want forbidden", err)
	}
}

func TestCompatSignalRWireRefusalAfterAuth(t *testing.T) {
	w := newImportWorld(t)
	svc, err := compat.NewService()
	if err != nil {
		t.Fatal(err)
	}
	// Evidenced blocker: the finite manifest carries no SignalR
	// record at all, and every advertised version is unsettled
	// (HZN-001/HZN-004); no negotiate DTO can be settled without
	// guessing. Transport classification (access_token on a
	// SignalR path) already exists from SLICE-002.
	for _, rec := range svc.Records() {
		if strings.Contains(strings.ToLower(rec.Path), "signalr") {
			t.Fatalf("manifest unexpectedly records a signalr route: %s %s", rec.Method, rec.Path)
		}
		if rec.AdvertisedVersion != "" {
			t.Fatalf("record %s/%s advertises %q while HZN-001 is open", rec.Method, rec.Path, rec.AdvertisedVersion)
		}
	}
	records := svc.Resolve("POST", "/signalr/negotiate")
	if len(records) != 0 {
		t.Fatalf("negotiate resolved %d records, want 0 (no guessed route)", len(records))
	}
	refusalFor := func(raw string) error {
		a, verr := verify(t, w.db, raw)
		if verr != nil {
			return verr
		}
		var refusal error
		if err := w.run(t.Context(), func(q *storedb.Queries) error {
			refusal = svc.StreamWireRefusal(t.Context(), q, a, records)
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return refusal
	}
	_, raw := issue(t, w.db, "owner", "admin")
	if refusal := refusalFor(raw); !errors.Is(refusal, compat.ErrWireBlocked) {
		t.Fatalf("valid authority refusal = %v, want wire-blocked (HZN-001/HZN-004)", refusal)
	}
	// The service registry is wired on the composition root.
	if svc.Streams() == nil {
		t.Fatal("Service.Streams() is nil")
	}
}
