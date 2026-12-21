package client

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/raydenhui/HumanGPT/internal/config"
	"github.com/raydenhui/HumanGPT/internal/server"
	"github.com/raydenhui/HumanGPT/internal/store"
)

type testEnv struct {
	ts  *httptest.Server
	srv *server.Server
	st  *store.Store
	c   *Client
}

func newTestEnv(t *testing.T, opToken string) *testEnv {
	t.Helper()
	cfg, err := config.Load("", func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBPath = ":memory:"
	cfg.OperatorToken = opToken
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(cfg, st, "v-test")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.Shutdown()
		ts.Close()
		st.Close()
	})
	return &testEnv{ts: ts, srv: srv, st: st, c: New(ts.URL+"/", opToken, "alice")}
}

func (e *testEnv) park(t *testing.T, path, body string) <-chan *http.Response {
	t.Helper()
	ch := make(chan *http.Response, 1)
	go func() {
		resp, err := http.Post(e.ts.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			ch <- nil
			return
		}
		ch <- resp
	}()
	return ch
}

func (e *testEnv) waitPending(t *testing.T) RequestItem {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rows, err := e.c.ListRequests(ctx, false, "", 0)
		if err == nil && len(rows) > 0 {
			return rows[0]
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("no pending request appeared")
	return RequestItem{}
}

func TestOperatorFallback(t *testing.T) {
	t.Setenv("HUMANGPT_OPERATOR", "qa-bot")
	c := New("http://127.0.0.1:8000/", "", "")
	if c.BaseURL() != "http://127.0.0.1:8000" || c.Operator() != "qa-bot" {
		t.Fatalf("base=%q op=%q", c.BaseURL(), c.Operator())
	}
}

func TestNormalizeOSUsername(t *testing.T) {
	cases := map[string]string{
		`WORKSTATION\alice`: "alice",
		`CORP\jdoe`:         "jdoe",
		"DOMAIN/bob":        "bob",
		"alice":             "alice",
		"  ":                "",
	}
	for in, want := range cases {
		if got := normalizeOSUsername(in); got != want {
			t.Errorf("normalizeOSUsername(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMetaRequestsClaimDeltaAndAnswer(t *testing.T) {
	e := newTestEnv(t, "")
	ctx := context.Background()

	meta, err := e.c.Meta(ctx)
	if err != nil || meta.Version != "v-test" || meta.Pending != 0 || len(meta.Models) != 1 {
		t.Fatalf("meta=%+v err=%v", meta, err)
	}

	ch := e.park(t, "/v1/chat/completions",
		`{"model":"human-gpt","stream":true,"messages":[{"role":"user","content":"count"}]}`)
	item := e.waitPending(t)
	if item.Snippet != "count" || !item.Stream {
		t.Fatalf("item=%+v", item)
	}

	if err := e.c.Claim(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	detail, err := e.c.GetRequest(ctx, item.ID)
	if err != nil || detail.Request.ClaimedBy == nil || *detail.Request.ClaimedBy != "alice" {
		t.Fatalf("detail=%+v err=%v", detail, err)
	}

	if err := e.c.Delta(ctx, item.ID, "One"); err != nil {
		t.Fatal(err)
	}
	if err := e.c.Answer(ctx, item.ID, AnswerInput{Text: "One two"}); err != nil {
		t.Fatal(err)
	}
	resp := <-ch
	if resp == nil {
		t.Fatal("nil response")
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "One") || !strings.Contains(string(raw), " two") {
		t.Fatalf("status=%d body=%s", resp.StatusCode, raw)
	}

	done, err := e.c.ListRequests(ctx, true, "count", 10)
	if err != nil || len(done) != 1 || done[0].ID != item.ID {
		t.Fatalf("done=%+v err=%v", done, err)
	}
	if err := e.c.Requeue(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	pending, err := e.c.ListRequests(ctx, false, "", 10)
	if err != nil || len(pending) != 1 {
		t.Fatalf("pending=%+v err=%v", pending, err)
	}
}

func TestDiscardAndTimeout(t *testing.T) {
	e := newTestEnv(t, "")
	ctx := context.Background()

	ch1 := e.park(t, "/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"a"}]}`)
	item1 := e.waitPending(t)
	if err := e.c.Discard(ctx, item1.ID); err != nil {
		t.Fatal(err)
	}
	if r := <-ch1; r.StatusCode != 503 {
		t.Fatalf("discard status %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	ch2 := e.park(t, "/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"b"}]}`)
	item2 := e.waitPending(t)
	if err := e.c.Timeout(ctx, item2.ID); err != nil {
		t.Fatal(err)
	}
	if r := <-ch2; r.StatusCode != 504 {
		t.Fatalf("timeout status %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
}

func TestTemplatesSettingsAndModels(t *testing.T) {
	e := newTestEnv(t, "")
	ctx := context.Background()

	if err := e.c.SaveTemplate(ctx, "quick reply", "All good!"); err != nil {
		t.Fatal(err)
	}
	ts, err := e.c.ListTemplates(ctx)
	if err != nil || len(ts) != 1 || ts[0].Name != "quick reply" || ts[0].Body != "All good!" {
		t.Fatalf("templates=%+v err=%v", ts, err)
	}
	if err := e.c.DeleteTemplate(ctx, "quick reply"); err != nil {
		t.Fatal(err)
	}

	s, err := e.c.GetSettings(ctx)
	if err != nil || s.StreamMode != "word-chunk" {
		t.Fatalf("settings=%+v err=%v", s, err)
	}
	updated, err := e.c.PutSettings(ctx, Settings{StreamMode: "once", ChunkDelayMS: 50, APIKey: "sk-client-1"})
	if err != nil || updated.StreamMode != "once" || updated.ChunkDelayMS != 50 || updated.APIKey != "sk-client-1" {
		t.Fatalf("updated=%+v err=%v", updated, err)
	}
	got, err := e.c.GetSettings(ctx)
	if err != nil || got.APIKey != "sk-client-1" {
		t.Fatalf("got=%+v err=%v", got, err)
	}

	if err := e.c.SaveModel(ctx, "team/gpt-x", "Team model", json.RawMessage(`{"in":1}`)); err != nil {
		t.Fatal(err)
	}
	ms, err := e.c.ListModels(ctx)
	if err != nil || len(ms) != 2 || ms[1].ID != "team/gpt-x" || ms[1].Description != "Team model" {
		t.Fatalf("models=%+v err=%v", ms, err)
	}
	if err := e.c.DeleteModel(ctx, "team/gpt-x"); err != nil {
		t.Fatal(err)
	}
}

func TestOperatorTokenAuth(t *testing.T) {
	e := newTestEnv(t, "secret-token")
	ctx := context.Background()

	bad := New(e.ts.URL, "wrong", "alice")
	_, err := bad.Meta(ctx)
	var apiErr *Error
	if !errors.As(err, &apiErr) || apiErr.Status != 401 || apiErr.Code != "invalid_operator_token" {
		t.Fatalf("got %v", err)
	}
	if _, err := e.c.Meta(ctx); err != nil {
		t.Fatalf("valid token failed: %v", err)
	}
}

func TestSubscribeEvents(t *testing.T) {
	e := newTestEnv(t, "tok")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	events, errc := e.c.Subscribe(ctx)

	select {
	case ev := <-events:
		if ev.Type != "hello" {
			t.Fatalf("first event %+v", ev)
		}
	case err := <-errc:
		t.Fatalf("subscribe failed: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for hello")
	}

	ch := e.park(t, "/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"sse"}]}`)
	select {
	case ev := <-events:
		if ev.Type != "request.created" || ev.State != "pending" {
			t.Fatalf("expected request.created, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for request.created")
	}

	item := e.waitPending(t)
	_ = e.c.Discard(context.Background(), item.ID)
	(<-ch).Body.Close()

	select {
	case ev := <-events:
		if ev.Type != "request.updated" || ev.State != "discarded" {
			t.Fatalf("expected request.updated, got %+v", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timeout waiting for request.updated")
	}

	cancel()
	for range events {
	}
	if err, ok := <-errc; ok && err != nil {
		t.Fatalf("unexpected stream error on cancel: %v", err)
	}
}

func TestInjectError(t *testing.T) {
	e := newTestEnv(t, "")
	ctx := context.Background()

	ch := e.park(t, "/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"err"}]}`)
	item := e.waitPending(t)

	if err := e.c.InjectError(ctx, item.ID, ErrorInput{
		Status:      429,
		Code:        "rate_limit_exceeded",
		Message:     "limit hit",
		RetryAfterS: 9,
	}); err != nil {
		t.Fatalf("InjectError failed: %v", err)
	}

	resp := <-ch
	if resp == nil {
		t.Fatal("nil http response")
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 429 || resp.Header.Get("Retry-After") != "9" {
		t.Fatalf("status=%d retry=%q body=%s", resp.StatusCode, resp.Header.Get("Retry-After"), string(body))
	}
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	errObj := decoded["error"].(map[string]any)
	if errObj["code"] != "rate_limit_exceeded" || errObj["message"] != "limit hit" {
		t.Fatalf("error body=%+v", decoded)
	}
}

func TestResendRequestAndReloadRulesError(t *testing.T) {
	e := newTestEnv(t, "")
	ctx := context.Background()

	if _, _, err := e.c.ReloadRules(ctx); err == nil {
		t.Fatal("expected error when no rules file is configured")
	}

	errCh := make(chan int, 1)
	go func() {
		status, err := e.c.ResendRequest(ctx, "/v1/chat/completions",
			json.RawMessage(`{"model":"human-gpt","messages":[{"role":"user","content":"resent"}]}`), "")
		if err != nil {
			errCh <- -1
			return
		}
		errCh <- status
	}()

	item := e.waitPending(t)
	if item.Snippet != "resent" {
		t.Fatalf("snippet=%q, want resent", item.Snippet)
	}
	if err := e.c.Answer(ctx, item.ID, AnswerInput{Text: "ok"}); err != nil {
		t.Fatal(err)
	}
	if code := <-errCh; code != http.StatusOK {
		t.Fatalf("resend status=%d, want 200", code)
	}
}

func TestResendRequestUsesStreamClientWithoutHTTPTimeout(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(120 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer ts.Close()

	c := New(ts.URL, "", "alice")
	c.http.Timeout = 40 * time.Millisecond

	status, err := c.ResendRequest(context.Background(), "/v1/chat/completions", json.RawMessage(`{}`), "")
	if err != nil {
		t.Fatalf("ResendRequest timed out using c.http instead of c.stream: %v", err)
	}
	if status != http.StatusOK {
		t.Fatalf("status=%d, want 200", status)
	}
}
