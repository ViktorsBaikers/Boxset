package notify_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/ViktorsBaikers/Boxset/internal/notify"
)

type fakeCommitter struct {
	mu    sync.Mutex
	err   error
	calls int
}

func (f *fakeCommitter) CommitIntent(_ context.Context, _ notify.Intent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.err
}

func (f *fakeCommitter) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

type fakeSender struct {
	mu    sync.Mutex
	fn    func(intent notify.Intent, attempt int) (string, error)
	calls map[string]int
}

func (f *fakeSender) Send(_ context.Context, intent notify.Intent, attempt int) (string, error) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[intent.Identity]++
	fn := f.fn
	f.mu.Unlock()
	if fn == nil {
		return notify.OutcomeDelivered, nil
	}
	return fn(intent, attempt)
}

func (f *fakeSender) count(identity string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[identity]
}

type fakeReconciler struct {
	fn func(intent notify.Intent, attempt int) (string, error)
}

func (f *fakeReconciler) Reconcile(_ context.Context, intent notify.Intent, attempt int) (string, error) {
	return f.fn(intent, attempt)
}

func intentOf(identity string, destinationID int64) notify.Intent {
	return notify.Intent{
		Identity: identity,
		Message: notify.Message{
			Kind:        notify.MessageEvent,
			Destination: notify.Destination{ID: destinationID, Kind: "webhook"},
			Identities:  []string{"ev-" + identity},
		},
	}
}

func newDispatcher(t *testing.T, c *fakeCommitter, s *fakeSender, r notify.Reconciler, max int) *notify.Dispatcher {
	t.Helper()
	d, err := notify.NewDispatcher(c, s, r, max)
	if err != nil {
		t.Fatalf("NewDispatcher: %v", err)
	}
	return d
}

// TestDeliveryLostAck proves a lost acknowledgement after the effect
// happened never causes a blind second send: the attempt stays unknown
// until reconciliation reports the destination really received it.
func TestDeliveryLostAck(t *testing.T) {
	committer := &fakeCommitter{}
	var committedBeforeSend bool
	sender := &fakeSender{fn: func(_ notify.Intent, _ int) (string, error) {
		committedBeforeSend = committer.count() >= 1
		return notify.OutcomeUnknown, nil
	}}
	reconciler := &fakeReconciler{fn: func(_ notify.Intent, _ int) (string, error) {
		return notify.OutcomeDelivered, nil
	}}
	d := newDispatcher(t, committer, sender, reconciler, 3)

	got, err := d.Accept(context.Background(), intentOf("lost-a", 7))
	if err != nil {
		t.Fatalf("Accept: %v", err)
	}
	if !committedBeforeSend {
		t.Fatal("sender ran before the intent was committed")
	}
	if got.State != notify.StateUnknown || got.Attempts != 1 || got.Reason != "lost_ack" {
		t.Fatalf("after lost ack: %+v, want unknown/1/lost_ack", got)
	}
	if got.NextAction() != "reconcile" {
		t.Fatalf("NextAction = %q, want reconcile", got.NextAction())
	}

	if _, err := d.Retry(context.Background()); err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if n := sender.count("lost-a"); n != 1 {
		t.Fatalf("Retry resent a lost-ack attempt: sends = %d, want 1", n)
	}

	changed, err := d.ReconcileUnknown(context.Background())
	if err != nil {
		t.Fatalf("ReconcileUnknown: %v", err)
	}
	if len(changed) != 1 {
		t.Fatalf("reconciled = %d, want 1", len(changed))
	}
	got, ok := d.Get("lost-a")
	if !ok || got.State != notify.StateDelivered || got.Reason != "reconciled_delivered" {
		t.Fatalf("after reconcile: %+v ok=%v, want delivered/reconciled_delivered", got, ok)
	}
	if n := sender.count("lost-a"); n != 1 {
		t.Fatalf("reconciliation resent: sends = %d, want 1", n)
	}
}

// TestDeliveryCommitBeforePublish proves a failed commit publishes
// nothing: no attempt is retained and the sender never runs.
func TestDeliveryCommitBeforePublish(t *testing.T) {
	committer := &fakeCommitter{err: errors.New("disk full")}
	sender := &fakeSender{}
	d := newDispatcher(t, committer, sender, nil, 3)

	if _, err := d.Accept(context.Background(), intentOf("no-commit", 7)); err == nil {
		t.Fatal("Accept with failing committer returned nil error")
	}
	if n := sender.count("no-commit"); n != 0 {
		t.Fatalf("sender ran %d times without a commit", n)
	}
	if _, ok := d.Get("no-commit"); ok {
		t.Fatal("uncommitted intent was retained")
	}
}

// TestDeliveryDisableStops proves disable is a fence, not a cancel: an
// in-flight attempt finishes, new work is retained but not sent, and
// re-enable resumes pending work without replaying the in-flight one.
func TestDeliveryDisableStops(t *testing.T) {
	committer := &fakeCommitter{}
	entered := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	sender := &fakeSender{fn: func(intent notify.Intent, _ int) (string, error) {
		if intent.Identity == "blocked" {
			once.Do(func() { close(entered) })
			<-release
		}
		return notify.OutcomeDelivered, nil
	}}
	d := newDispatcher(t, committer, sender, nil, 3)
	ctx := context.Background()

	done := make(chan notify.Attempt, 1)
	go func() {
		got, err := d.Accept(ctx, intentOf("blocked", 7))
		if err != nil {
			t.Errorf("Accept blocked: %v", err)
		}
		done <- got
	}()
	<-entered

	d.Disable(7)
	d.Enable(7)
	if _, err := d.Retry(ctx); err != nil {
		t.Fatalf("Retry during in-flight: %v", err)
	}
	if n := sender.count("blocked"); n != 1 {
		t.Fatalf("re-enable replayed the in-flight attempt: sends = %d, want 1", n)
	}
	close(release)
	if got := <-done; got.State != notify.StateDelivered {
		t.Fatalf("accepted effect did not finish under disable fence: %+v", got)
	}

	d.Disable(7)
	held, err := d.Accept(ctx, intentOf("held", 7))
	if err != nil {
		t.Fatalf("Accept while disabled: %v", err)
	}
	if held.State != notify.StatePending || committer.count() != 2 {
		t.Fatalf("disabled destination intent: %+v commits=%d, want pending retained and committed", held, committer.count())
	}
	if _, err := d.Retry(ctx); err != nil {
		t.Fatalf("Retry while disabled: %v", err)
	}
	if n := sender.count("held"); n != 0 {
		t.Fatalf("disabled destination was sent %d times, want 0", n)
	}

	d.Enable(7)
	if _, err := d.Retry(ctx); err != nil {
		t.Fatalf("Retry after enable: %v", err)
	}
	got, _ := d.Get("held")
	if got.State != notify.StateDelivered || sender.count("held") != 1 {
		t.Fatalf("after enable: %+v sends=%d, want delivered/1", got, sender.count("held"))
	}
}
