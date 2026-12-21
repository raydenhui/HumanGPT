// Package queue parks /v1 requests until an operator answers them.
//
// A parked request is a Waiter: the HTTP handler blocks on it while the
// operator API pushes live deltas and, at the end, one Outcome. The waiters
// live in this process, so HumanGPT runs as a single process.
package queue

import (
	"encoding/json"
	"errors"
	"sync"
	"time"

	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/store"
)

// ErrNotStreaming is returned when a delta is pushed to a non-streaming request.
var ErrNotStreaming = errors.New("request is not streaming")

// Outcome is how a parked request ended.
type Outcome struct {
	State        string              // a store.State* value
	Answer       openai.Answer       // set when answered
	Envelope     any                 // *openai.ChatCompletion, *openai.Response, or *openai.Completion
	Body         []byte              // the envelope as stored
	InjectErr    *openai.InjectError // set when failed via error injection
	ChunkDelayMS int                 // optional per-answer word delay override
	StreamMode   string              // optional per-answer stream mode override
}

// Answered reports whether the outcome carries an answer.
func (o *Outcome) Answered() bool {
	return o.State == store.StateAnswered || o.State == store.StateStreamed
}

// Err is the client-facing error for an outcome without an answer.
func (o *Outcome) Err(timeout time.Duration) *openai.APIError {
	if o.InjectErr != nil {
		return o.InjectErr.ToAPIError()
	}
	switch o.State {
	case store.StateDiscarded:
		return openai.Discarded()
	case store.StateTimedOut:
		return openai.Timeout(int(timeout.Seconds()))
	default:
		return openai.Interrupted()
	}
}

// Waiter is one parked request.
type Waiter struct {
	mu      sync.Mutex
	deltas  []string
	emitted string
	outcome *Outcome
	signal  chan struct{}
	timer   *time.Timer
}

func newWaiter() *Waiter { return &Waiter{signal: make(chan struct{}, 1)} }

func (w *Waiter) notify() {
	select {
	case w.signal <- struct{}{}:
	default:
	}
}

// C fires when there is something new to read with Drain.
func (w *Waiter) C() <-chan struct{} { return w.signal }

// Drain returns the deltas pushed since the last call, and the outcome once
// the request has ended. Deltas always come before the outcome.
func (w *Waiter) Drain() ([]string, *Outcome) {
	w.mu.Lock()
	defer w.mu.Unlock()
	d := w.deltas
	w.deltas = nil
	return d, w.outcome
}

// Ended reports whether the request has an outcome, without draining.
func (w *Waiter) Ended() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.outcome != nil
}

func (w *Waiter) push(delta string) {
	w.mu.Lock()
	w.deltas = append(w.deltas, delta)
	w.emitted += delta
	w.mu.Unlock()
	w.notify()
}

func (w *Waiter) resolve(o *Outcome) {
	w.mu.Lock()
	w.outcome = o
	if w.timer != nil {
		w.timer.Stop()
	}
	w.mu.Unlock()
	w.notify()
}

// Event is published whenever a request is created or changes state.
type Event struct {
	Type  string `json:"type"` // "request.created" or "request.updated"
	ID    string `json:"id"`
	State string `json:"state"`
}

// Queue owns the waiters and keeps the store and the event hub in step.
type Queue struct {
	store   *store.Store
	hub     *Hub
	mu      sync.Mutex
	waiters map[string]*Waiter
	timeout time.Duration
}

// New returns a queue. A timeout of 0 means requests wait forever.
func New(s *store.Store, hub *Hub, timeout time.Duration) *Queue {
	return &Queue{store: s, hub: hub, waiters: map[string]*Waiter{}, timeout: timeout}
}

// Timeout is the configured wait limit.
func (q *Queue) Timeout() time.Duration {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.timeout
}

// SetTimeout updates the wait limit applied to newly submitted requests.
func (q *Queue) SetTimeout(d time.Duration) {
	q.mu.Lock()
	q.timeout = d
	q.mu.Unlock()
}

// Submit stores a new pending request and parks it.
func (q *Queue) Submit(r *store.Request) (*Waiter, error) {
	w := newWaiter()
	q.mu.Lock()
	timeout := q.timeout
	q.waiters[r.ID] = w
	q.mu.Unlock()
	if err := q.store.CreateRequest(r); err != nil {
		q.forget(r.ID)
		return nil, err
	}
	if timeout > 0 {
		id := r.ID
		w.mu.Lock()
		w.timer = time.AfterFunc(timeout, func() { _ = q.Release(id, store.StateTimedOut) })
		w.mu.Unlock()
	}
	q.hub.Publish(Event{Type: "request.created", ID: r.ID, State: store.StatePending})
	return w, nil
}

func (q *Queue) waiter(id string) *Waiter {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.waiters[id]
}

// HasWaiter reports whether a live HTTP client is still waiting on id.
func (q *Queue) HasWaiter(id string) bool {
	q.mu.Lock()
	w, ok := q.waiters[id]
	q.mu.Unlock()
	return ok && !w.Ended()
}

func (q *Queue) forget(id string) *Waiter {
	q.mu.Lock()
	defer q.mu.Unlock()
	w := q.waiters[id]
	delete(q.waiters, id)
	return w
}

// Delta pushes one live piece of text to a parked streaming request.
func (q *Queue) Delta(id, text string) error {
	r, err := q.store.GetRequest(id)
	if err != nil {
		return err
	}
	if r.State != store.StatePending {
		return store.ErrNotPending
	}
	if !r.Stream {
		return ErrNotStreaming
	}
	if w := q.waiter(id); w != nil && text != "" {
		w.push(text)
	}
	return nil
}

// Emitted is the text already streamed to a parked request.
func (q *Queue) Emitted(id string) string {
	w := q.waiter(id)
	if w == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.emitted
}

// Answer stores the answer and wakes the parked request. Only the first
// answer wins; a later one gets store.ErrNotPending.
func (q *Queue) Answer(id, operator string, stream bool, a openai.Answer, envelope any) error {
	return q.AnswerWithOptions(id, operator, stream, a, envelope, 0, "")
}

// AnswerWithDelay stores the answer with a per-answer streaming delay override.
func (q *Queue) AnswerWithDelay(id, operator string, stream bool, a openai.Answer, envelope any, chunkDelayMS int) error {
	return q.AnswerWithOptions(id, operator, stream, a, envelope, chunkDelayMS, "")
}

// AnswerWithOptions stores the answer with optional per-answer streaming delay and mode overrides.
func (q *Queue) AnswerWithOptions(id, operator string, stream bool, a openai.Answer, envelope any, chunkDelayMS int, streamMode string) error {
	body, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	answer, _ := json.Marshal(a)
	state := store.StateAnswered
	if stream {
		state = store.StateStreamed
	}
	resp := &store.Response{Body: body, Answer: answer, FinishReason: a.FinishReason}
	if err := q.store.Complete(id, state, operator, resp); err != nil {
		return err
	}
	if w := q.forget(id); w != nil {
		w.resolve(&Outcome{State: state, Answer: a, Envelope: envelope, Body: body, ChunkDelayMS: chunkDelayMS, StreamMode: streamMode})
	}
	q.hub.Publish(Event{Type: "request.updated", ID: id, State: state})
	return nil
}

// Fail ends a pending request with an injected client error.
func (q *Queue) Fail(id string, inj *openai.InjectError) error {
	if err := q.store.Release(id, store.StateErrored); err != nil {
		return err
	}
	if w := q.forget(id); w != nil {
		w.resolve(&Outcome{State: store.StateErrored, InjectErr: inj})
	}
	q.hub.Publish(Event{Type: "request.updated", ID: id, State: store.StateErrored})
	return nil
}

// Release ends a pending request without an answer.
func (q *Queue) Release(id, state string) error {
	if err := q.store.Release(id, state); err != nil {
		return err
	}
	if w := q.forget(id); w != nil {
		w.resolve(&Outcome{State: state})
	}
	q.hub.Publish(Event{Type: "request.updated", ID: id, State: state})
	return nil
}

// DiscardAll discards every pending request and returns how many were released.
func (q *Queue) DiscardAll() (int, error) {
	rows, err := q.store.ListRequests(store.ListFilter{Pending: true, Limit: 100000})
	if err != nil {
		return 0, err
	}
	discarded := 0
	for _, r := range rows {
		if err := q.Release(r.ID, store.StateDiscarded); err != nil {
			if errors.Is(err, store.ErrNotPending) || errors.Is(err, store.ErrNotFound) {
				continue
			}
			return discarded, err
		}
		discarded++
	}
	return discarded, nil
}

// Requeue puts a finished request back in the queue. Its client is gone, so
// an answer is stored but not sent anywhere.
func (q *Queue) Requeue(id string) error {
	if err := q.store.Requeue(id); err != nil {
		return err
	}
	q.hub.Publish(Event{Type: "request.updated", ID: id, State: store.StatePending})
	return nil
}

// Claim records who is working on a request.
func (q *Queue) Claim(id, operator string) error {
	if err := q.store.Claim(id, operator); err != nil {
		return err
	}
	r, err := q.store.GetRequest(id)
	if err == nil {
		q.hub.Publish(Event{Type: "request.updated", ID: id, State: r.State})
	}
	return nil
}

// InterruptAll releases every parked request because the server is stopping.
func (q *Queue) InterruptAll() {
	ids, _ := q.store.InterruptPending()
	q.mu.Lock()
	waiters := q.waiters
	q.waiters = map[string]*Waiter{}
	q.mu.Unlock()
	for _, w := range waiters {
		w.resolve(&Outcome{State: store.StateInterrupted})
	}
	for _, id := range ids {
		q.hub.Publish(Event{Type: "request.updated", ID: id, State: store.StateInterrupted})
	}
}
