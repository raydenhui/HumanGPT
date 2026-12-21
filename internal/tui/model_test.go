package tui

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/config"
	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/server"
	"github.com/raydenhui/HumanGPT/internal/store"
)

type tuiHarness struct {
	t   *testing.T
	ts  *httptest.Server
	srv *server.Server
	st  *store.Store
	c   *client.Client
	m   *Model
}

func newTUIHarness(t *testing.T) *tuiHarness {
	t.Helper()
	cfg, err := config.Load("", func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBPath = ":memory:"
	st, err := store.Open(cfg.DBPath)
	if err != nil {
		t.Fatal(err)
	}
	srv, err := server.New(cfg, st, "v-tui")
	if err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(func() {
		srv.Shutdown()
		ts.Close()
		st.Close()
	})
	c := client.New(ts.URL, "", "alice")
	m := New(Options{Client: c, ServerLabel: "127.0.0.1:8000", DisableSSE: true})
	m.Update(tea.WindowSizeMsg{Width: 110, Height: 34})
	return &tuiHarness{t: t, ts: ts, srv: srv, st: st, c: c, m: m}
}

func (h *tuiHarness) park(path, body string) <-chan *http.Response {
	h.t.Helper()
	ch := make(chan *http.Response, 1)
	go func() {
		resp, err := http.Post(h.ts.URL+path, "application/json", strings.NewReader(body))
		if err != nil {
			ch <- nil
			return
		}
		ch <- resp
	}()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if n, _ := h.st.CountPending(); n > 0 {
			return ch
		}
		time.Sleep(5 * time.Millisecond)
	}
	h.t.Fatal("request never appeared in store")
	return ch
}

// drive executes cmd synchronously (expanding BatchMsg) and feeds any resulting
// messages back into m.Update, skipping background ticks and blink timers.
func (h *tuiHarness) drive(cmd tea.Cmd) {
	h.t.Helper()
	queue := []tea.Cmd{cmd}
	for steps := 0; len(queue) > 0; steps++ {
		if steps > 100 {
			h.t.Fatal("drive exceeded 100 command steps")
		}
		cur := queue[0]
		queue = queue[1:]
		if cur == nil {
			continue
		}
		done := make(chan tea.Msg, 1)
		go func(fn tea.Cmd) {
			done <- fn()
		}(cur)
		var msg tea.Msg
		select {
		case msg = <-done:
		case <-time.After(150 * time.Millisecond):
			// Long-lived tea.Tick (toast clear / cursor blink) — skip in synchronous tests.
			continue
		}
		if msg == nil {
			continue
		}
		if batch, ok := msg.(tea.BatchMsg); ok {
			queue = append(queue, batch...)
			continue
		}
		_, next := h.m.Update(msg)
		if next != nil {
			queue = append(queue, next)
		}
	}
}

func (h *tuiHarness) sendKey(k tea.KeyMsg) {
	_, cmd := h.m.Update(k)
	h.drive(cmd)
}

func (h *tuiHarness) sendRunes(s string) {
	for _, r := range s {
		if r == '\n' {
			h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
			continue
		}
		h.sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
}

func keyChar(s string) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(s)}
}

func TestInitialRenderAndNarrowResize(t *testing.T) {
	h := newTUIHarness(t)
	h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[
		{"role":"system","content":"Be brief."},
		{"role":"user","content":[
			{"type":"text","text":"Describe this photo"},
			{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}
		]}
	],"tools":[{"type":"function","function":{"name":"get_weather","description":"Forecast"}}]}`)

	h.drive(h.m.Init())
	view := h.m.View()
	for _, want := range []string{"HumanGPT", "1 Queue (1)", "Describe this photo", "get_weather", "[image]", "Be brief."} {
		if !strings.Contains(view, want) {
			t.Fatalf("view missing %q:\n%s", want, view)
		}
	}

	// Narrow and tiny resizes must render cleanly without panicking.
	h.m.Update(tea.WindowSizeMsg{Width: 60, Height: 20})
	if v := h.m.View(); !strings.Contains(v, "QUEUE (1)") {
		t.Fatalf("narrow view:\n%s", v)
	}
	h.m.Update(tea.WindowSizeMsg{Width: 30, Height: 10})
	_ = h.m.View()
}

func TestLiveWordChunkStreamingFlow(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","stream":true,"messages":[{"role":"user","content":"say hi"}]}`)
	h.drive(h.m.Init())

	// Focus composer -> auto-claims and enters composing mode.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	if !h.m.composing {
		t.Fatal("expected composing=true")
	}
	row, _ := h.st.GetRequest(h.m.pending[0].ID)
	if row.ClaimedBy == nil || *row.ClaimedBy != "alice" {
		t.Fatalf("expected claimed by alice, got %+v", row.ClaimedBy)
	}

	// Typing "Hello " locks "Hello" inline and sends it via /delta.
	h.sendRunes("Hello ")
	if got := h.m.locked[row.ID]; got != "Hello" {
		t.Fatalf("locked prefix = %q, want Hello", got)
	}
	view := h.m.View()
	if strings.Contains(view, "Sent: Hello") {
		t.Fatalf("did not expect separate Sent: bar above composer:\n%s", view)
	}
	if !strings.Contains(view, "Hello") {
		t.Fatalf("expected inline locked text in view:\n%s", view)
	}
	// Backspacing the remaining trailing space cannot modify locked "Hello".
	h.sendKey(tea.KeyMsg{Type: tea.KeyBackspace})
	h.sendKey(tea.KeyMsg{Type: tea.KeyBackspace})
	if h.m.locked[row.ID] != "Hello" {
		t.Fatalf("expected locked text to stay immutable after backspace, got %q", h.m.locked[row.ID])
	}
	h.sendRunes(" ")

	// Type remaining word and submit with Ctrl+S.
	h.sendRunes("world")
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})

	resp := <-ch
	if resp == nil || resp.StatusCode != 200 {
		t.Fatalf("bad response: %v", resp)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	body := string(raw)
	if !strings.Contains(body, `"content":"Hello"`) || !strings.Contains(body, `"content":" world"`) || !strings.Contains(body, "[DONE]") {
		t.Fatalf("unexpected SSE body:\n%s", body)
	}
}

func TestTemplatePickerAndOnceModeReply(t *testing.T) {
	h := newTUIHarness(t)
	if err := h.c.SaveTemplate(context.Background(), "canned", "Approved answer"); err != nil {
		t.Fatal(err)
	}
	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","stream_mode":"once","messages":[{"role":"user","content":"check"}]}`)
	h.drive(h.m.Init())

	// Open template picker with T and insert with Enter.
	h.sendKey(keyChar("T"))
	if h.m.modal != modalTplPicker {
		t.Fatal("expected template picker open")
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	if h.m.modal == modalTplPicker || !h.m.composing || h.m.composer.Value() != "Approved answer" {
		t.Fatalf("modal=%v composing=%v val=%q", h.m.modal, h.m.composing, h.m.composer.Value())
	}

	// Submit with Alt+Enter.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter, Alt: true})
	resp := <-ch
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "Approved answer") {
		t.Fatalf("status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestDiscardTimeoutRawHelpAndFilter(t *testing.T) {
	h := newTUIHarness(t)
	ch1 := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"alpha"}]}`)
	ch2 := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"beta"}]}`)
	h.drive(h.m.Init())

	// Toggle raw JSON and help overlay.
	h.sendKey(keyChar("r"))
	if !h.m.showRaw || !strings.Contains(h.m.View(), `"alpha"`) {
		t.Fatalf("raw JSON view missing")
	}
	h.sendKey(keyChar("?"))
	if h.m.modal != modalHelp || !strings.Contains(h.m.View(), "HumanGPT TUI Help") {
		t.Fatalf("help modal missing")
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.modal == modalHelp {
		t.Fatal("help modal should close")
	}

	// Filter to "beta", then clear filter.
	h.sendKey(keyChar("/"))
	h.sendRunes("beta")
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	if len(h.m.pending) != 1 || h.m.pending[0].Snippet != "beta" {
		t.Fatalf("filtered pending=%+v", h.m.pending)
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
	if len(h.m.pending) != 2 {
		t.Fatalf("unfiltered pending=%d", len(h.m.pending))
	}

	// Discard first (503) and timeout second (504).
	h.sendKey(keyChar("d"))
	h.sendKey(keyChar("y"))
	if r := <-ch1; r.StatusCode != 503 {
		t.Fatalf("discard status %d", r.StatusCode)
	} else {
		r.Body.Close()
	}

	h.sendKey(keyChar("x"))
	h.sendKey(keyChar("y"))
	if r := <-ch2; r.StatusCode != 504 {
		t.Fatalf("timeout status %d", r.StatusCode)
	} else {
		r.Body.Close()
	}
}

func TestHistoryTabAndRequeue(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"done item"}]}`)
	h.drive(h.m.Init())
	id := h.m.pending[0].ID
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendRunes("Finished")
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	(<-ch).Body.Close()

	h.sendKey(keyChar("2"))
	if h.m.activeTab != tabHistory || len(h.m.history) != 1 {
		t.Fatalf("tab=%d history=%d", h.m.activeTab, len(h.m.history))
	}
	if !strings.Contains(h.m.View(), "HISTORY (1)") {
		t.Fatalf("history view:\n%s", h.m.View())
	}

	h.sendKey(keyChar("R"))
	h.sendKey(keyChar("y"))
	row, _ := h.st.GetRequest(id)
	if row.State != store.StatePending {
		t.Fatalf("expected requeued pending, got %s", row.State)
	}
}

func TestTemplatesTabCRUD(t *testing.T) {
	h := newTUIHarness(t)
	h.drive(h.m.Init())
	h.sendKey(keyChar("3"))
	if h.m.activeTab != tabTemplates {
		t.Fatal("expected templates tab")
	}

	// Create template.
	h.sendKey(keyChar("n"))
	h.sendRunes("greet")
	h.sendKey(tea.KeyMsg{Type: tea.KeyTab})
	h.sendRunes("Hello user")
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if len(h.m.templates) != 1 || h.m.templates[0].Name != "greet" {
		t.Fatalf("templates=%+v", h.m.templates)
	}

	// Edit template.
	h.sendKey(keyChar("e"))
	h.sendRunes("!")
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if h.m.templates[0].Body != "Hello user!" {
		t.Fatalf("edited body=%q", h.m.templates[0].Body)
	}

	// Delete template.
	h.sendKey(keyChar("d"))
	h.sendKey(keyChar("y"))
	if len(h.m.templates) != 0 {
		t.Fatalf("expected templates deleted, got %+v", h.m.templates)
	}
}

func TestSettingsTabAndModels(t *testing.T) {
	h := newTUIHarness(t)
	h.drive(h.m.Init())
	h.sendKey(keyChar("4"))
	if h.m.activeTab != tabSettings {
		t.Fatal("expected settings tab")
	}

	// Cycle stream mode (word-chunk -> char-chunk -> once -> word-chunk) and bump chunk delay.
	h.sendKey(keyChar("m"))
	if h.m.settings.StreamMode != openai.ModeCharChunk {
		t.Fatalf("mode=%s, want char-chunk", h.m.settings.StreamMode)
	}
	h.sendKey(keyChar("m"))
	if h.m.settings.StreamMode != openai.ModeOnce {
		t.Fatalf("mode=%s, want once", h.m.settings.StreamMode)
	}
	h.sendKey(keyChar("m"))
	if h.m.settings.StreamMode != openai.ModeWordChunk {
		t.Fatalf("mode=%s, want word-chunk", h.m.settings.StreamMode)
	}
	h.sendKey(keyChar("m"))
	h.sendKey(keyChar("m"))
	if h.m.settings.StreamMode != openai.ModeOnce {
		t.Fatalf("mode=%s", h.m.settings.StreamMode)
	}
	h.sendKey(keyChar("+"))
	if h.m.settings.ChunkDelayMS != 25 {
		t.Fatalf("delay=%d", h.m.settings.ChunkDelayMS)
	}
	h.sendKey(keyChar("-"))
	if h.m.settings.ChunkDelayMS != 0 {
		t.Fatalf("delay=%d", h.m.settings.ChunkDelayMS)
	}

	// Add a model, then delete it.
	h.sendKey(keyChar("n"))
	h.sendRunes("custom-gpt")
	h.sendKey(tea.KeyMsg{Type: tea.KeyTab})
	h.sendRunes("My custom model")
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if len(h.m.models) != 2 || h.m.models[1].ID != "custom-gpt" {
		t.Fatalf("models=%+v", h.m.models)
	}

	h.sendKey(keyChar("j"))
	h.sendKey(keyChar("d"))
	h.sendKey(keyChar("y"))
	if len(h.m.models) != 1 {
		t.Fatalf("models after delete=%+v", h.m.models)
	}

	// Deleting a config-only model shows a friendly error toast.
	h.sendKey(keyChar("d"))
	h.sendKey(keyChar("y"))
	if !h.m.toastIsErr || !strings.Contains(h.m.toast, "models.json") {
		t.Fatalf("toast=%q isErr=%v", h.m.toast, h.m.toastIsErr)
	}
}

func TestSSEEventAndDisconnectUpdatesState(t *testing.T) {
	h := newTUIHarness(t)
	h.drive(h.m.Init())

	h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"from sse"}]}`)
	_, cmd := h.m.Update(sseEventMsg{ev: client.Event{Type: "request.created", State: store.StatePending}})
	h.drive(cmd)
	if len(h.m.pending) != 1 || h.m.pending[0].Snippet != "from sse" {
		t.Fatalf("pending after sse=%+v", h.m.pending)
	}

	_, cmd = h.m.Update(sseClosedMsg{err: io.EOF})
	if h.m.connected {
		t.Fatal("expected disconnected on sseClosedMsg")
	}
	_ = cmd
}

func TestLiveSSESubscriptionConnectsAndCancelsCleanly(t *testing.T) {
	cfg, _ := config.Load("", func(string) (string, bool) { return "", false })
	cfg.DBPath = ":memory:"
	st, _ := store.Open(cfg.DBPath)
	srv, _ := server.New(cfg, st, "v-sse")
	ts := httptest.NewServer(srv.Handler())
	defer func() {
		srv.Shutdown()
		ts.Close()
		st.Close()
	}()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	m := New(Options{Client: client.New(ts.URL, "", "alice")})
	m.ctx = ctx

	msg := m.startSSE()()
	started, ok := msg.(sseStartedMsg)
	if !ok {
		t.Fatalf("expected sseStartedMsg, got %T", msg)
	}
	m.Update(started)

	evMsg := m.waitSSE()()
	ev, ok := evMsg.(sseEventMsg)
	if !ok || ev.ev.Type != "hello" {
		t.Fatalf("expected hello event, got %#v", evMsg)
	}
	cancel()
	if m.sseCancel != nil {
		m.sseCancel()
	}
}
