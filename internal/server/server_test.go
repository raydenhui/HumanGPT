package server

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/raydenhui/HumanGPT/internal/config"
	"github.com/raydenhui/HumanGPT/internal/store"
)

type harness struct {
	t   *testing.T
	srv *Server
	ts  *httptest.Server
	st  *store.Store
}

func newHarness(t *testing.T, mutate ...func(*config.Config)) *harness {
	t.Helper()
	cfg, err := config.Load("", func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBPath = ":memory:"
	cfg.RequestTimeout = 30 * time.Second
	for _, m := range mutate {
		m(cfg)
	}
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(cfg, st, "test")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.Shutdown()
		ts.Close()
		st.Close()
	})
	return &harness{t: t, srv: srv, ts: ts, st: st}
}

type result struct {
	status int
	header http.Header
	body   string
}

func (h *harness) do(method, path, body string, headers ...string) result {
	h.t.Helper()
	req, _ := http.NewRequest(method, h.ts.URL+path, strings.NewReader(body))
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return result{resp.StatusCode, resp.Header, string(b)}
}

// park starts a /v1 call in the background and returns a channel with its result.
func (h *harness) park(path, body string) <-chan result {
	ch := make(chan result, 1)
	go func() {
		req, _ := http.NewRequest(http.MethodPost, h.ts.URL+path, strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			ch <- result{status: -1, body: err.Error()}
			return
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		ch <- result{resp.StatusCode, resp.Header, string(b)}
	}()
	return ch
}

func (h *harness) pendingID() string {
	h.t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		rows, _ := h.st.ListRequests(store.ListFilter{Pending: true})
		if len(rows) == 1 {
			return rows[0].ID
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatal("no pending request")
	return ""
}

func (h *harness) answer(id, body string) result {
	h.t.Helper()
	return h.do(http.MethodPost, "/api/requests/"+id+"/answer", body)
}

func wait(t *testing.T, ch <-chan result) result {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(5 * time.Second):
		t.Fatal("parked call never returned")
	}
	return result{}
}

func decodeMap(t *testing.T, s string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(s), &m); err != nil {
		t.Fatalf("%v: %s", err, s)
	}
	return m
}

func errCode(t *testing.T, s string) any {
	return decodeMap(t, s)["error"].(map[string]any)["code"]
}

const chatBody = `{"model":"human-gpt","messages":[{"role":"user","content":"hi"}]}`

func TestChatRoundTrip(t *testing.T) {
	h := newHarness(t)
	ch := h.park("/v1/chat/completions", chatBody)
	id := h.pendingID()
	if r := h.answer(id, `{"text":"Hello!","operator":"alice"}`); r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	r := wait(t, ch)
	if r.status != 200 || !strings.HasPrefix(r.header.Get("Content-Type"), "application/json") {
		t.Fatalf("%d %s", r.status, r.body)
	}
	m := decodeMap(t, r.body)
	msg := m["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if msg["content"] != "Hello!" || m["object"] != "chat.completion" {
		t.Fatalf("%v", m)
	}
	row, _ := h.st.GetRequest(id)
	if row.State != store.StateAnswered || *row.AnsweredBy != "alice" {
		t.Fatalf("%+v", row)
	}
	if r := h.answer(id, `{"text":"again"}`); r.status != 409 || errCode(t, r.body) != "request_not_pending" {
		t.Fatalf("second answer %d %s", r.status, r.body)
	}
}

func TestChatToolCallAnswer(t *testing.T) {
	h := newHarness(t)
	ch := h.park("/v1/chat/completions", `{"model":"m","messages":[{"role":"user","content":"x"}],
		"tools":[{"type":"function","function":{"name":"get_weather","parameters":{"type":"object"}}}]}`)
	id := h.pendingID()
	r := h.answer(id, `{"tool_calls":[{"name":"get_weather","arguments":{"city":"Paris"}},{"name":"other","arguments":"{\"a\":1}"}]}`)
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	m := decodeMap(t, wait(t, ch).body)
	choice := m["choices"].([]any)[0].(map[string]any)
	calls := choice["message"].(map[string]any)["tool_calls"].([]any)
	if choice["finish_reason"] != "tool_calls" || len(calls) != 2 {
		t.Fatalf("%v", choice)
	}
	fn := calls[0].(map[string]any)["function"].(map[string]any)
	if fn["arguments"] != `{"city":"Paris"}` {
		t.Fatalf("object arguments become a string: %v", fn)
	}
}

func TestAnswerValidation(t *testing.T) {
	h := newHarness(t)
	h.park("/v1/chat/completions", chatBody)
	id := h.pendingID()
	for _, body := range []string{
		`{"tool_calls":[{"name":""}]}`,
		`{"tool_calls":[{"name":"f","arguments":"{bad"}]}`,
		`{"finish_reason":"weird"}`,
		`{not json`,
	} {
		if r := h.answer(id, body); r.status != 400 {
			t.Errorf("%s: %d %s", body, r.status, r.body)
		}
	}
	if r := h.answer("req_missing", `{"text":"x"}`); r.status != 404 {
		t.Fatalf("missing %d", r.status)
	}
}

func readSSE(body string) []string {
	var frames []string
	for _, f := range strings.Split(strings.TrimSpace(body), "\n\n") {
		if f != "" {
			frames = append(frames, f)
		}
	}
	return frames
}

func TestChatStreamLiveDeltas(t *testing.T) {
	h := newHarness(t)
	ch := h.park("/v1/chat/completions", `{"model":"m","stream":true,"stream_options":{"include_usage":true},
		"messages":[{"role":"user","content":"count"}]}`)
	id := h.pendingID()
	for _, w := range []string{"One", " two"} {
		if r := h.do(http.MethodPost, "/api/requests/"+id+"/delta", fmt.Sprintf(`{"text":%q}`, w)); r.status != 200 {
			t.Fatalf("delta %d %s", r.status, r.body)
		}
	}
	detail := decodeMap(t, h.do(http.MethodGet, "/api/requests/"+id, "").body)
	if detail["emitted"] != "One two" {
		t.Fatalf("emitted %v", detail["emitted"])
	}
	h.answer(id, `{"text":"One two three"}`)
	r := wait(t, ch)
	if !strings.HasPrefix(r.header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("content type %q", r.header.Get("Content-Type"))
	}
	frames := readSSE(r.body)
	if frames[len(frames)-1] != "data: [DONE]" {
		t.Fatalf("last frame %q", frames[len(frames)-1])
	}
	var text strings.Builder
	for _, f := range frames[:len(frames)-1] {
		m := decodeMap(t, strings.TrimPrefix(f, "data: "))
		choices := m["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		if c, ok := choices[0].(map[string]any)["delta"].(map[string]any)["content"].(string); ok {
			text.WriteString(c)
		}
	}
	if text.String() != "One two three" {
		t.Fatalf("text %q", text.String())
	}
	row, _ := h.st.GetRequest(id)
	if row.State != store.StateStreamed {
		t.Fatal(row.State)
	}
}

func TestDeltaRejectedForNonStreaming(t *testing.T) {
	h := newHarness(t)
	h.park("/v1/chat/completions", chatBody)
	id := h.pendingID()
	if r := h.do(http.MethodPost, "/api/requests/"+id+"/delta", `{"text":"x"}`); r.status != 409 {
		t.Fatalf("%d", r.status)
	}
	if r := h.do(http.MethodPost, "/api/requests/"+id+"/delta", `{}`); r.status != 400 {
		t.Fatalf("missing text %d", r.status)
	}
}

func TestResponsesStreamToolCall(t *testing.T) {
	h := newHarness(t)
	ch := h.park("/v1/responses", `{"model":"m","input":"weather?","stream":true,
		"tools":[{"type":"function","name":"get_weather","parameters":{"type":"object"}}]}`)
	id := h.pendingID()
	h.answer(id, `{"tool_calls":[{"name":"get_weather","arguments":{"city":"Paris"}}]}`)
	frames := readSSE(wait(t, ch).body)
	var names []string
	for _, f := range frames {
		names = append(names, strings.TrimPrefix(strings.SplitN(f, "\n", 2)[0], "event: "))
	}
	want := "response.created,response.in_progress,response.output_item.added,response.function_call_arguments.delta," +
		"response.function_call_arguments.done,response.output_item.done,response.completed"
	if strings.Join(names, ",") != want {
		t.Fatalf("events %v", names)
	}
}

func TestResponsesNonStreaming(t *testing.T) {
	h := newHarness(t)
	ch := h.park("/v1/responses", `{"model":"m","input":"hi"}`)
	h.answer(h.pendingID(), `{"text":"Hello"}`)
	m := decodeMap(t, wait(t, ch).body)
	if m["object"] != "response" || m["status"] != "completed" {
		t.Fatalf("%v", m)
	}
	out := m["output"].([]any)[0].(map[string]any)
	if out["content"].([]any)[0].(map[string]any)["text"] != "Hello" {
		t.Fatalf("%v", out)
	}
}

func TestReleaseBeforeFirstFrameIsHTTPError(t *testing.T) {
	cases := []struct {
		action, code string
		status       int
	}{
		{"discard", "request_discarded", 503},
		{"timeout", "request_timeout", 504},
	}
	for _, tc := range cases {
		for _, stream := range []bool{false, true} {
			h := newHarness(t)
			ch := h.park("/v1/chat/completions", fmt.Sprintf(`{"model":"m","stream":%v,"messages":[{"role":"user","content":"x"}]}`, stream))
			id := h.pendingID()
			if r := h.do(http.MethodPost, "/api/requests/"+id+"/"+tc.action, ""); r.status != 200 {
				t.Fatalf("%s %d", tc.action, r.status)
			}
			r := wait(t, ch)
			if r.status != tc.status || errCode(t, r.body) != tc.code {
				t.Fatalf("%s stream=%v: %d %s", tc.action, stream, r.status, r.body)
			}
			if r := h.do(http.MethodPost, "/api/requests/"+id+"/"+tc.action, ""); r.status != 409 {
				t.Fatalf("twice: %d", r.status)
			}
		}
	}
}

func TestReleaseMidStreamSendsErrorFrame(t *testing.T) {
	h := newHarness(t)
	ch := h.park("/v1/chat/completions", `{"model":"m","stream":true,"messages":[{"role":"user","content":"x"}]}`)
	id := h.pendingID()
	h.do(http.MethodPost, "/api/requests/"+id+"/delta", `{"text":"Partial"}`)
	time.Sleep(50 * time.Millisecond) // let the delta go out first
	h.do(http.MethodPost, "/api/requests/"+id+"/discard", "")
	r := wait(t, ch)
	frames := readSSE(r.body)
	if r.status != 200 || len(frames) != 2 {
		t.Fatalf("%d %v", r.status, frames)
	}
	if errCode(t, strings.TrimPrefix(frames[1], "data: ")) != "request_discarded" {
		t.Fatalf("%v", frames)
	}
}

func TestTimeoutConfig(t *testing.T) {
	h := newHarness(t, func(c *config.Config) { c.RequestTimeout = 50 * time.Millisecond })
	r := wait(t, h.park("/v1/chat/completions", chatBody))
	if r.status != 504 {
		t.Fatalf("%d %s", r.status, r.body)
	}
}

func TestShutdownInterruptsParked(t *testing.T) {
	h := newHarness(t)
	ch := h.park("/v1/chat/completions", chatBody)
	h.pendingID()
	h.srv.Shutdown()
	r := wait(t, ch)
	if r.status != 503 || errCode(t, r.body) != "server_interrupted" {
		t.Fatalf("%d %s", r.status, r.body)
	}
}

func TestClientDisconnectCancels(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, h.ts.URL+"/v1/chat/completions", strings.NewReader(chatBody))
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			resp.Body.Close()
		}
	}()
	id := h.pendingID()
	cancel()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if row, _ := h.st.GetRequest(id); row.State == store.StateCancelled {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("request was not cancelled after the client left")
}

func TestBadRequests(t *testing.T) {
	h := newHarness(t)
	for path, body := range map[string]string{
		"/v1/chat/completions": `{"model":"m"}`,
		"/v1/responses":        `{"model":"m"}`,
	} {
		r := h.do(http.MethodPost, path, body)
		if r.status != 400 || errCode(t, r.body) != "invalid_request" {
			t.Fatalf("%s %d %s", path, r.status, r.body)
		}
	}
	if r := h.do(http.MethodPost, "/v1/chat/completions", "{"); r.status != 400 {
		t.Fatal(r.status)
	}
	if r := h.do(http.MethodGet, "/v1/nothing", ""); r.status != 404 || errCode(t, r.body) != "unknown_url" {
		t.Fatalf("%d %s", r.status, r.body)
	}
}

func TestModels(t *testing.T) {
	h := newHarness(t)
	m := decodeMap(t, h.do(http.MethodGet, "/v1/models", "").body)
	data := m["data"].([]any)
	if m["object"] != "list" || len(data) != 1 || data[0].(map[string]any)["id"] != "human-gpt" {
		t.Fatalf("%v", m)
	}
	if r := h.do(http.MethodPut, "/api/models/team/gpt-x", `{"description":"Team model","pricing":{"input":1}}`); r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	got := decodeMap(t, h.do(http.MethodGet, "/v1/models/team/gpt-x", "").body)
	if got["description"] != "Team model" || got["pricing"].(map[string]any)["input"] != 1.0 {
		t.Fatalf("%v", got)
	}
	if r := h.do(http.MethodGet, "/v1/models/nope", ""); r.status != 404 || errCode(t, r.body) != "model_not_found" {
		t.Fatalf("%d", r.status)
	}
	if r := h.do(http.MethodPut, "/api/models/x", `{"pricing":"{bad"}`); r.status != 200 {
		// a JSON string is valid JSON, so it is accepted as is
		t.Fatalf("%d %s", r.status, r.body)
	}
	if r := h.do(http.MethodDelete, "/api/models/team/gpt-x", ""); r.status != 200 {
		t.Fatal(r.status)
	}
	if r := h.do(http.MethodDelete, "/api/models/team/gpt-x", ""); r.status != 404 {
		t.Fatal(r.status)
	}
}

func TestModelsAdvertiseVisionCapabilities(t *testing.T) {
	h := newHarness(t)
	list := decodeMap(t, h.do(http.MethodGet, "/v1/models", "").body)
	data := list["data"].([]any)
	if len(data) == 0 {
		t.Fatal("expected at least one model")
	}
	first := data[0].(map[string]any)
	single := decodeMap(t, h.do(http.MethodGet, "/v1/models/human-gpt", "").body)

	for _, entry := range []map[string]any{first, single} {
		if entry["supports_vision"] != true {
			t.Fatalf("expected supports_vision=true, got %+v", entry)
		}
		if entry["max_model_len"] != float64(128000) || entry["context_length"] != float64(128000) {
			t.Fatalf("unexpected context window fields: %+v", entry)
		}
		mods, ok := entry["input_modalities"].([]any)
		if !ok || len(mods) != 2 || mods[0] != "text" || mods[1] != "image" {
			t.Fatalf("unexpected input_modalities: %+v", entry["input_modalities"])
		}
		arch, ok := entry["architecture"].(map[string]any)
		if !ok {
			t.Fatalf("missing architecture: %+v", entry)
		}
		archMods, _ := arch["input_modalities"].([]any)
		if len(archMods) != 2 || archMods[0] != "text" || archMods[1] != "image" {
			t.Fatalf("unexpected architecture.input_modalities: %+v", arch)
		}
		caps, ok := entry["capabilities"].(map[string]any)
		if !ok || caps["vision"] != true {
			t.Fatalf("unexpected capabilities: %+v", entry["capabilities"])
		}
	}
}

func TestAPIKey(t *testing.T) {
	h := newHarness(t, func(c *config.Config) { c.APIKey = "sk-test" })
	if r := h.do(http.MethodGet, "/v1/models", ""); r.status != 401 || r.header.Get("WWW-Authenticate") != "Bearer" ||
		errCode(t, r.body) != "invalid_api_key" {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if r := h.do(http.MethodGet, "/v1/models", "", "Authorization", "Bearer wrong"); r.status != 401 {
		t.Fatal(r.status)
	}
	if r := h.do(http.MethodGet, "/v1/models", "", "Authorization", "Bearer sk-test"); r.status != 200 {
		t.Fatal(r.status)
	}
	if r := h.do(http.MethodGet, "/api/meta", ""); r.status != 200 {
		t.Fatalf("operator API needs no API key: %d", r.status)
	}
}

func TestOperatorToken(t *testing.T) {
	h := newHarness(t, func(c *config.Config) { c.OperatorToken = "op-secret" })
	if r := h.do(http.MethodGet, "/api/meta", ""); r.status != 401 || errCode(t, r.body) != "invalid_operator_token" {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if r := h.do(http.MethodGet, "/api/meta", "", "Authorization", "Bearer op-secret"); r.status != 200 {
		t.Fatal(r.status)
	}
	if r := h.do(http.MethodGet, "/v1/models", ""); r.status != 200 {
		t.Fatal("the /v1 API does not need the operator token")
	}
}

func TestCORS(t *testing.T) {
	h := newHarness(t)
	r := h.do(http.MethodOptions, "/v1/chat/completions", "", "Origin", "http://app.local",
		"Access-Control-Request-Method", "POST", "Access-Control-Request-Headers", "authorization,content-type")
	if r.status != 204 || r.header.Get("Access-Control-Allow-Origin") != "*" ||
		r.header.Get("Access-Control-Allow-Headers") != "authorization,content-type" {
		t.Fatalf("%d %v", r.status, r.header)
	}
	h2 := newHarness(t, func(c *config.Config) { c.CORSOrigins = []string{"http://ok.local"} })
	if r := h2.do(http.MethodGet, "/v1/models", "", "Origin", "http://ok.local"); r.header.Get("Access-Control-Allow-Origin") != "http://ok.local" {
		t.Fatal("listed origin")
	}
	if r := h2.do(http.MethodGet, "/v1/models", "", "Origin", "http://evil.local"); r.header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatal("unlisted origin")
	}
}

func TestOperatorListDetailClaimRequeue(t *testing.T) {
	h := newHarness(t)
	ch := h.park("/v1/chat/completions", `{"model":"m","messages":[{"role":"user","content":"find flights"}],
		"tools":[{"type":"function","function":{"name":"search"}}]}`)
	id := h.pendingID()
	list := decodeMap(t, h.do(http.MethodGet, "/api/requests", "").body)["requests"].([]any)
	item := list[0].(map[string]any)
	if item["id"] != id || item["snippet"] != "find flights" || item["tools"].([]any)[0] != "search" {
		t.Fatalf("%v", item)
	}
	if r := h.do(http.MethodPost, "/api/requests/"+id+"/claim", `{"operator":"bob"}`); r.status != 200 {
		t.Fatal(r.status)
	}
	d := decodeMap(t, h.do(http.MethodGet, "/api/requests/"+id, "").body)
	if d["request"].(map[string]any)["claimed_by"] != "bob" || d["response"] != nil {
		t.Fatalf("%v", d)
	}
	if d["summary"].(map[string]any)["messages"].([]any)[0].(map[string]any)["text"] != "find flights" {
		t.Fatal("summary")
	}
	h.answer(id, `{"text":"done"}`)
	wait(t, ch)
	done := decodeMap(t, h.do(http.MethodGet, "/api/requests?state=done", "").body)["requests"].([]any)
	if len(done) != 1 {
		t.Fatal("history")
	}
	d = decodeMap(t, h.do(http.MethodGet, "/api/requests/"+id, "").body)
	if d["response"] == nil || d["answer"].(map[string]any)["text"] != "done" {
		t.Fatalf("%v", d)
	}
	if r := h.do(http.MethodPost, "/api/requests/"+id+"/requeue", ""); r.status != 200 {
		t.Fatal(r.status)
	}
	if r := h.do(http.MethodPost, "/api/requests/"+id+"/requeue", ""); r.status != 409 {
		t.Fatalf("requeue pending: %d", r.status)
	}
	if r := h.do(http.MethodGet, "/api/requests/nope", ""); r.status != 404 {
		t.Fatal(r.status)
	}
	if r := h.do(http.MethodPost, "/api/requests/nope/claim", ""); r.status != 404 {
		t.Fatal(r.status)
	}
}

func TestTemplatesAndSettings(t *testing.T) {
	h := newHarness(t)
	if r := h.do(http.MethodPut, "/api/templates/greeting", `{"body":"Hello!"}`); r.status != 200 {
		t.Fatal(r.status)
	}
	ts := decodeMap(t, h.do(http.MethodGet, "/api/templates", "").body)["templates"].([]any)
	if len(ts) != 1 || ts[0].(map[string]any)["body"] != "Hello!" {
		t.Fatalf("%v", ts)
	}
	if r := h.do(http.MethodDelete, "/api/templates/greeting", ""); r.status != 200 {
		t.Fatal(r.status)
	}
	if r := h.do(http.MethodDelete, "/api/templates/greeting", ""); r.status != 404 {
		t.Fatal(r.status)
	}

	s := decodeMap(t, h.do(http.MethodGet, "/api/settings", "").body)
	if s["stream_mode"] != "word-chunk" {
		t.Fatalf("%v", s)
	}
	if r := h.do(http.MethodPut, "/api/settings", `{"stream_mode":"once"}`); r.status != 200 {
		t.Fatal(r.status)
	}
	if r := h.do(http.MethodPut, "/api/settings", `{"stream_mode":"fast"}`); r.status != 400 {
		t.Fatal(r.status)
	}
	if r := h.do(http.MethodPut, "/api/settings", `{"stream_chunk_delay_ms":-5}`); r.status != 400 {
		t.Fatal(r.status)
	}
	// The default applies to new requests that do not pick a mode.
	h.park("/v1/chat/completions", chatBody)
	row, _ := h.st.GetRequest(h.pendingID())
	if row.StreamMode != "once" {
		t.Fatal(row.StreamMode)
	}
	meta := decodeMap(t, h.do(http.MethodGet, "/api/meta", "").body)
	if meta["pending"] != 1.0 || !strings.HasSuffix(meta["api_base_url"].(string), "/v1") || meta["version"] != "test" {
		t.Fatalf("%v", meta)
	}
}

func TestEventsStream(t *testing.T) {
	h := newHarness(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.ts.URL+"/api/events", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	lines := bufio.NewScanner(resp.Body)
	next := func() string {
		for lines.Scan() {
			if l := lines.Text(); strings.HasPrefix(l, "event: ") {
				return strings.TrimPrefix(l, "event: ")
			}
		}
		return ""
	}
	if next() != "hello" {
		t.Fatal("hello first")
	}
	h.park("/v1/chat/completions", chatBody)
	if e := next(); e != "request.created" {
		t.Fatalf("got %q", e)
	}
	id := h.pendingID()
	h.do(http.MethodPost, "/api/requests/"+id+"/discard", "")
	if e := next(); e != "request.updated" {
		t.Fatalf("got %q", e)
	}
}

func TestStartupInterruptsLeftoverPending(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	_ = st.CreateRequest(&store.Request{ID: "req_old", Endpoint: "/v1/chat/completions", Model: "m",
		Body: []byte(`{}`), Summary: []byte(`{}`), StreamMode: "once"})
	cfg, _ := config.Load("", func(string) (string, bool) { return "", false })
	if _, err := New(cfg, st, "x"); err != nil {
		t.Fatal(err)
	}
	row, _ := st.GetRequest("req_old")
	if row.State != store.StateInterrupted {
		t.Fatal(row.State)
	}
}

func TestHealthAndRoot(t *testing.T) {
	h := newHarness(t)
	if r := h.do(http.MethodGet, "/healthz", ""); r.status != 200 || decodeMap(t, r.body)["ok"] != true {
		t.Fatal(r.body)
	}
	if r := h.do(http.MethodGet, "/", ""); r.status != 200 || !bytes.Contains([]byte(r.body), []byte("humangpt attach")) {
		t.Fatal(r.body)
	}
	if r := h.do(http.MethodGet, "/api/nothing", ""); r.status != 404 {
		t.Fatal(r.status)
	}
}

func TestSettingsAPIKeyLiveUpdate(t *testing.T) {
	h := newHarness(t)

	// Starts in open ("any") mode.
	if r := h.do(http.MethodGet, "/v1/models", ""); r.status != 200 {
		t.Fatalf("expected 200 without key, got %d", r.status)
	}

	// Set a live API key through settings.
	rPut := h.do(http.MethodPut, "/api/settings", `{"api_key":"sk-live-123"}`)
	if rPut.status != 200 || decodeMap(t, rPut.body)["api_key"] != "sk-live-123" {
		t.Fatalf("put settings failed: %d %s", rPut.status, rPut.body)
	}
	meta := decodeMap(t, h.do(http.MethodGet, "/api/meta", "").body)
	if meta["api_key_mode"] != "fixed" {
		t.Fatalf("api_key_mode=%v, want fixed", meta["api_key_mode"])
	}
	if r := h.do(http.MethodGet, "/v1/models", ""); r.status != 401 {
		t.Fatalf("missing key should return 401, got %d", r.status)
	}
	if r := h.do(http.MethodGet, "/v1/models", "", "Authorization", "Bearer wrong"); r.status != 401 {
		t.Fatalf("wrong key should return 401, got %d", r.status)
	}
	if r := h.do(http.MethodGet, "/v1/models", "", "Authorization", "Bearer sk-live-123"); r.status != 200 {
		t.Fatalf("matching key should return 200, got %d", r.status)
	}

	// Clearing the key returns to "any" mode.
	if r := h.do(http.MethodPut, "/api/settings", `{"api_key":""}`); r.status != 200 {
		t.Fatalf("clear key failed: %d %s", r.status, r.body)
	}
	meta = decodeMap(t, h.do(http.MethodGet, "/api/meta", "").body)
	if meta["api_key_mode"] != "any" {
		t.Fatalf("api_key_mode=%v, want any", meta["api_key_mode"])
	}
	if r := h.do(http.MethodGet, "/v1/models", ""); r.status != 200 {
		t.Fatalf("cleared key should allow 200, got %d", r.status)
	}
}
