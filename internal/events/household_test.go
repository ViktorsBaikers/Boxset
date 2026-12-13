package events_test

// Household-private request frames: one typed audience (the linked
// requester or a current admin) is decided at publish, at replay admission,
// at the final write of a queued frame and on idle expiry, so a foreign
// member's stream never carries another member's request invalidation and
// a revoked audience closes the affected stream while others continue.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ViktorsBaikers/Boxset/internal/api"
	"github.com/ViktorsBaikers/Boxset/internal/auth"
	"github.com/ViktorsBaikers/Boxset/internal/events"
)

func (w *world) member(name string) auth.Session {
	w.t.Helper()
	s := w.user(name, auth.RoleMember)
	w.named[name] = s
	return s
}

func TestHouseholdLivePrivacy(t *testing.T) {
	t.Run("live audience", func(t *testing.T) {
		w := newWorld(t, options{})
		alice := w.member("alice")
		w.member("bob")
		w.named["vera"] = w.user("vera", auth.RoleViewer)

		a := w.open("alice", "")
		defer a.close()
		b := w.open("bob", "")
		defer b.close()
		vera := w.open("vera", "")
		defer vera.close()
		adm := w.open("admin", "")
		defer adm.close()
		for _, s := range []*sse{a, b, vera, adm} {
			if h, err := s.read(); err != nil || h.event != "hello" {
				t.Fatalf("hello = %q %v", h.event, err)
			}
		}

		// A private frame naming no requester is refused whole: it reaches
		// nobody, so the next frame every stream reads is the system frame
		// published after it.
		w.hub.Publish(events.Event{Name: events.NameRequest, Payload: api.EventRequest{RequestID: 9, Revision: 2}})
		w.hub.Publish(events.Event{Name: events.NameSystem, Payload: api.EventSystem{State: "ready"}})
		for name, s := range map[string]*sse{"alice": a, "bob": b, "vera": vera, "admin": adm} {
			f, err := s.read()
			if err != nil || f.event != "system" {
				t.Fatalf("%s after refused frame = %q %v, want system", name, f.event, err)
			}
		}

		w.hub.Publish(events.Event{Name: events.NameRequest, RequesterID: alice.User.ID, Payload: api.EventRequest{RequestID: 9, Revision: 2}})
		for name, s := range map[string]*sse{"alice": a, "admin": adm} {
			f, err := s.read()
			if err != nil || f.event != "request" {
				t.Fatalf("%s live request frame = %q %v", name, f.event, err)
			}
			var payload api.EventRequest
			if err := json.Unmarshal(f.data, &payload); err != nil || payload.RequestID != 9 || payload.Revision != 2 {
				t.Fatalf("%s payload = %+v %v", name, payload, err)
			}
		}
		// Foreign member and viewer receive none of it: their next frame is
		// the system frame published after, queued behind nothing private.
		w.hub.Publish(events.Event{Name: events.NameSystem, Payload: api.EventSystem{State: "ready"}})
		for name, s := range map[string]*sse{"bob": b, "vera": vera} {
			f, err := s.read()
			if err != nil || f.event != "system" {
				t.Fatalf("%s next frame = %q %v, want system (no private frame ahead of it)", name, f.event, err)
			}
		}
	})

	t.Run("replay audience", func(t *testing.T) {
		w := newWorld(t, options{})
		alice := w.member("alice")
		w.member("bob")

		w.hub.Publish(events.Event{Name: events.NameRequest, RequesterID: alice.User.ID, Payload: api.EventRequest{RequestID: 9, Revision: 2}})
		cursor := fmt.Sprintf("%d.boot-events.0", w.admin.RestoreEpoch)

		a := w.open("alice", cursor)
		defer a.close()
		if h, err := a.read(); err != nil || h.event != "hello" {
			t.Fatalf("alice hello = %q %v", h.event, err)
		}
		f, err := a.read()
		if err != nil || f.event != "request" {
			t.Fatalf("alice replay = %q %v, want request", f.event, err)
		}

		b := w.open("bob", cursor)
		defer b.close()
		if h, err := b.read(); err != nil || h.event != "hello" {
			t.Fatalf("bob hello = %q %v", h.event, err)
		}
		w.hub.Publish(events.Event{Name: events.NameSystem, Payload: api.EventSystem{State: "ready"}})
		f, err = b.read()
		if err != nil || f.event != "system" {
			t.Fatalf("bob replay next = %q %v, want system (private frame not replayed)", f.event, err)
		}
	})

	t.Run("final write audience", func(t *testing.T) {
		var audience atomic.Bool
		w := newWorld(t, options{audience: func(context.Context, auth.CredentialRef, int64) bool {
			return audience.Load()
		}})
		alice := w.member("alice")
		w.hub.Publish(events.Event{Name: events.NameRequest, RequesterID: alice.User.ID, Payload: api.EventRequest{RequestID: 9, Revision: 2}})

		addr, gated, openGate := gatedStream(t, w)
		defer openGate()
		conn := blockedPeer(t, addr, gated, "alice", "Last-Event-ID", fmt.Sprintf("%d.boot-events.0", w.admin.RestoreEpoch), "Connection", "close")
		// The frame is queued and its write still held; the audience ends
		// before the gate opens, so the final write must refuse it.
		audience.Store(false)
		openGate()

		stream := readHead(t, conn)
		if hello, err := stream.read(); err != nil || hello.event != "hello" {
			t.Fatalf("hello = %q %v", hello.event, err)
		}
		expectClosed(t, stream, 5*time.Second)
		if record := w.logs.find("audience_revoked"); record == "" {
			t.Fatalf("final-write refusal was not recorded: %q", w.logs.records)
		}
	})

	t.Run("idle expiry", func(t *testing.T) {
		w := newWorld(t, options{heartbeat: 50 * time.Millisecond, revoke: func(call int) bool { return call > 3 }})
		w.member("alice")
		s := w.open("alice", "")
		defer s.close()
		if h, err := s.read(); err != nil || h.event != "hello" {
			t.Fatalf("hello = %q %v", h.event, err)
		}
		// Authority ends while the stream sits idle: the next idle proof is
		// refused and the stream closes within its heartbeat bound.
		expectClosed(t, s, 5*time.Second)
	})

	t.Run("overflow resync scoped", func(t *testing.T) {
		w := newWorld(t, options{})
		alice := w.member("alice")
		w.member("bob")
		a := w.open("alice", "")
		defer a.close()
		b := w.open("bob", "")
		defer b.close()
		for _, s := range []*sse{a, b} {
			if h, err := s.read(); err != nil || h.event != "hello" {
				t.Fatalf("hello = %q %v", h.event, err)
			}
		}
		w.hub.Publish(events.Event{
			Name:        events.NameRequest,
			RequesterID: alice.User.ID,
			Payload:     map[string]any{"blob": strings.Repeat("x", 9000)},
		})
		f, err := a.read()
		if err != nil || f.event != "resync" {
			t.Fatalf("alice overflow frame = %q %v, want resync", f.event, err)
		}
		w.hub.Publish(events.Event{Name: events.NameSystem, Payload: api.EventSystem{State: "ready"}})
		f, err = b.read()
		if err != nil || f.event != "system" {
			t.Fatalf("bob next = %q %v, want system (overflow resync is scoped)", f.event, err)
		}
	})
}
