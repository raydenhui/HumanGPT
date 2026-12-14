package queue

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/store"
)

func setup(t *testing.T, timeout time.Duration) (*Queue, *store.Store, *Hub) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	hub := NewHub()
	return New(st, hub, timeout), st, hub
}

func submit(t *testing.T, q *Queue, id string, stream bool) *Waiter {
	t.Helper()
	w, err := q.Submit(&store.Request{ID: id, Endpoint: openai.EndpointChat, Model: "m",
		Body: []byte(`{}`), Summary: []byte(`{}`), Stream: stream, StreamMode: "word-chunk"})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func waitOutcome(t *testing.T, w *Waiter) ([]string, *Outcome) {
	t.Helper()
	var all []string
	deadline := time.After(2 * time.Second)
	for {
		d, out := w.Drain()
		all = append(all, d...)
		if out != nil {
			return all, out
		}
		select {
		case <-w.C():
		case <-deadline:
			t.Fatal("no outcome")
		}
	}
}

func answer(text string) (openai.Answer, any) {
	a := openai.Answer{Text: text}
	_ = a.Normalize()
	return a, openai.BuildChat(openai.Meta{RequestID: "req_1", Model: "m"}, a)
}

func TestAnswerWakesWaiter(t *testing.T) {
	q, st, hub := setup(t, 0)
	events, cancel := hub.Subscribe()
	defer cancel()
	w := submit(t, q, "req_1", false)
	if e := <-events; e.Type != "request.created" || e.ID != "req_1" {
		t.Fatalf("%+v", e)
	}
	a, env := answer("hi")
	if err := q.Answer("req_1", "alice", false, a, env); err != nil {
		t.Fatal(err)
	}
	_, out := waitOutcome(t, w)
	if !out.Answered() || out.State != store.StateAnswered || out.Answer.Text != "hi" || len(out.Body) == 0 {
		t.Fatalf("%+v", out)
	}
	if e := <-events; e.Type != "request.updated" || e.State != store.StateAnswered {
		t.Fatalf("%+v", e)
	}
	if err := q.Answer("req_1", "bob", false, a, env); !errors.Is(err, store.ErrNotPending) {
		t.Fatalf("second answer: %v", err)
	}
	r, _ := st.GetRequest("req_1")
	if *r.AnsweredBy != "alice" {
		t.Fatal("answered by")
	}
}

func TestStreamedState(t *testing.T) {
	q, _, _ := setup(t, 0)
	w := submit(t, q, "req_1", true)
	a, env := answer("x")
	_ = q.Answer("req_1", "a", true, a, env)
	if _, out := waitOutcome(t, w); out.State != store.StateStreamed {
		t.Fatal(out.State)
	}
}

func TestDeltasComeBeforeOutcome(t *testing.T) {
	q, _, _ := setup(t, 0)
	w := submit(t, q, "req_1", true)
	for _, d := range []string{"one", " two", ""} {
		if err := q.Delta("req_1", d); err != nil {
			t.Fatal(err)
		}
	}
	if q.Emitted("req_1") != "one two" {
		t.Fatalf("emitted %q", q.Emitted("req_1"))
	}
	a, env := answer("one two three")
	_ = q.Answer("req_1", "a", true, a, env)
	deltas, out := waitOutcome(t, w)
	if len(deltas) != 2 || deltas[0] != "one" || out == nil {
		t.Fatalf("%v %v", deltas, out)
	}
	if err := q.Delta("req_1", "late"); !errors.Is(err, store.ErrNotPending) {
		t.Fatalf("late delta: %v", err)
	}
	if q.Emitted("req_1") != "" {
		t.Fatal("waiter should be gone")
	}
}

func TestDeltaRules(t *testing.T) {
	q, _, _ := setup(t, 0)
	submit(t, q, "req_plain", false)
	if err := q.Delta("req_plain", "x"); !errors.Is(err, ErrNotStreaming) {
		t.Fatalf("%v", err)
	}
	if err := q.Delta("nope", "x"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("%v", err)
	}
}

func TestTimeoutReleases(t *testing.T) {
	q, st, _ := setup(t, 50*time.Millisecond)
	w := submit(t, q, "req_1", false)
	_, out := waitOutcome(t, w)
	if out.State != store.StateTimedOut {
		t.Fatal(out.State)
	}
	if e := out.Err(q.Timeout()); e.Status != 504 {
		t.Fatalf("%+v", e)
	}
	r, _ := st.GetRequest("req_1")
	if r.State != store.StateTimedOut {
		t.Fatal(r.State)
	}
}

func TestAnswerStopsTheTimer(t *testing.T) {
	q, st, _ := setup(t, 80*time.Millisecond)
	submit(t, q, "req_1", false)
	a, env := answer("quick")
	_ = q.Answer("req_1", "a", false, a, env)
	time.Sleep(150 * time.Millisecond)
	r, _ := st.GetRequest("req_1")
	if r.State != store.StateAnswered {
		t.Fatalf("timer overwrote the answer: %s", r.State)
	}
}

func TestReleaseStates(t *testing.T) {
	for state, status := range map[string]int{store.StateDiscarded: 503, store.StateInterrupted: 503, store.StateCancelled: 503} {
		q, _, _ := setup(t, 0)
		w := submit(t, q, "req_1", false)
		if err := q.Release("req_1", state); err != nil {
			t.Fatal(err)
		}
		_, out := waitOutcome(t, w)
		if out.Answered() || out.Err(0).Status != status {
			t.Fatalf("%s: %+v", state, out)
		}
		if err := q.Release("req_1", state); !errors.Is(err, store.ErrNotPending) {
			t.Fatalf("release twice: %v", err)
		}
	}
}

func TestInterruptAll(t *testing.T) {
	q, st, _ := setup(t, 0)
	w1 := submit(t, q, "req_1", false)
	w2 := submit(t, q, "req_2", true)
	q.InterruptAll()
	for _, w := range []*Waiter{w1, w2} {
		if _, out := waitOutcome(t, w); out.State != store.StateInterrupted || out.Err(0).CodeString() != "server_interrupted" {
			t.Fatalf("%+v", out)
		}
	}
	if n, _ := st.CountPending(); n != 0 {
		t.Fatal(n)
	}
}

func TestRequeueAndClaim(t *testing.T) {
	q, st, hub := setup(t, 0)
	submit(t, q, "req_1", false)
	events, cancel := hub.Subscribe()
	defer cancel()
	if err := q.Claim("req_1", "alice"); err != nil {
		t.Fatal(err)
	}
	if e := <-events; e.ID != "req_1" || e.State != store.StatePending {
		t.Fatalf("%+v", e)
	}
	_ = q.Release("req_1", store.StateDiscarded)
	<-events
	if err := q.Requeue("req_1"); err != nil {
		t.Fatal(err)
	}
	r, _ := st.GetRequest("req_1")
	if r.State != store.StatePending || r.ClaimedBy != nil {
		t.Fatalf("%+v", r)
	}
	// The original client is gone, so answering a requeued request just stores it.
	a, env := answer("late answer")
	if err := q.Answer("req_1", "a", false, a, env); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentAnswersOnlyOneWins(t *testing.T) {
	q, _, _ := setup(t, 0)
	submit(t, q, "req_1", false)
	a, env := answer("x")
	var wg sync.WaitGroup
	var mu sync.Mutex
	wins := 0
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if q.Answer("req_1", "op", false, a, env) == nil {
				mu.Lock()
				wins++
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if wins != 1 {
		t.Fatalf("%d answers won", wins)
	}
}

func TestHubDropsOldestForSlowSubscriber(t *testing.T) {
	hub := NewHub()
	events, cancel := hub.Subscribe()
	for i := 0; i < 100; i++ {
		hub.Publish(Event{Type: "x", ID: string(rune('a' + i%26))})
	}
	if len(events) != 64 {
		t.Fatalf("buffer %d", len(events))
	}
	if hub.Subscribers() != 1 {
		t.Fatal("subscribers")
	}
	cancel()
	cancel() // safe twice
	if hub.Subscribers() != 0 {
		t.Fatal("unsubscribe")
	}
}

func TestSetTimeoutUpdatesNewlySubmittedRequests(t *testing.T) {
	q, _, _ := setup(t, time.Hour)
	q.SetTimeout(30 * time.Millisecond)
	if got := q.Timeout(); got != 30*time.Millisecond {
		t.Fatalf("Timeout=%v, want 30ms", got)
	}
	w := submit(t, q, "req_to", false)
	_, out := waitOutcome(t, w)
	if out.State != store.StateTimedOut {
		t.Fatalf("State=%q, want timed_out", out.State)
	}
}
