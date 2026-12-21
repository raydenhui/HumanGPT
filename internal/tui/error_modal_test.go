package tui

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/config"
	"github.com/raydenhui/HumanGPT/internal/server"
	"github.com/raydenhui/HumanGPT/internal/store"
)

func newTUIHarnessWithConfig(t *testing.T, mutate ...func(*config.Config)) *tuiHarness {
	t.Helper()
	cfg, err := config.Load("", func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	cfg.DBPath = ":memory:"
	for _, fn := range mutate {
		fn(cfg)
	}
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

func TestErrorModalPresets(t *testing.T) {
	// Preset 1: 429 with Retry-After: 5
	h := newTUIHarness(t)
	ch429 := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"limit"}]}`)
	h.drive(h.m.Init())

	h.sendKey(keyChar("e"))
	if h.m.modal != modalError {
		t.Fatal("error modal did not open on e")
	}
	if view := h.m.View(); !strings.Contains(view, "429 Rate Limit") {
		t.Fatalf("error modal missing preset label:\n%s", view)
	}
	h.sendKey(keyChar("1"))
	if h.m.modal == modalError {
		t.Fatal("error modal should close after preset 1")
	}
	resp := <-ch429
	if resp == nil || resp.StatusCode != http.StatusTooManyRequests || resp.Header.Get("Retry-After") != "5" {
		t.Fatalf("unexpected 429 response: %+v", resp)
	}
	resp.Body.Close()

	// Preset 5: finish_reason = length
	chLen := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"cut"}]}`)
	h.drive(h.m.loadRequests(false))
	h.sendKey(keyChar("e"))
	h.sendKey(keyChar("5"))
	respLen := <-chLen
	bodyLen, _ := io.ReadAll(respLen.Body)
	respLen.Body.Close()
	if respLen.StatusCode != http.StatusOK || !strings.Contains(string(bodyLen), `"finish_reason":"length"`) {
		t.Fatalf("unexpected length response (%d): %s", respLen.StatusCode, string(bodyLen))
	}

	// Preset 6: content_filter refusal
	chRef := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"bad"}]}`)
	h.drive(h.m.loadRequests(false))
	h.sendKey(keyChar("e"))
	h.sendKey(keyChar("6"))
	respRef := <-chRef
	bodyRef, _ := io.ReadAll(respRef.Body)
	respRef.Body.Close()
	if respRef.StatusCode != http.StatusOK ||
		!strings.Contains(string(bodyRef), `"finish_reason":"content_filter"`) ||
		!strings.Contains(string(bodyRef), `"refusal":"I cannot assist with that request."`) {
		t.Fatalf("unexpected refusal response (%d): %s", respRef.StatusCode, string(bodyRef))
	}
}

func TestErrorModalMidStreamDrop(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"stream drop"}],"stream":true}`)
	h.drive(h.m.Init())

	h.sendKey(keyChar("e"))
	h.sendKey(keyChar("8"))
	resp := <-ch
	if resp == nil {
		// Aborted before headers is also acceptable on sudden connection abort.
		return
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err == nil && strings.Contains(string(body), "[DONE]") {
		t.Fatalf("mid-stream drop unexpectedly completed with [DONE]: %s", string(body))
	}
}

func TestSuggestRuleBannerAndAccept(t *testing.T) {
	rulesPath := filepath.Join(t.TempDir(), "rules.yaml")
	yamlBody := `
unmatched: wait
rules:
  - name: auto-ping
    mode: auto
    match:
      user_regex: "^ping$"
    reply:
      text: "pong"
  - name: greet-suggest
    mode: suggest
    match:
      user_regex: "^hi (.+)$"
    reply:
      text: "Hello {{match.1}}!"
`
	if err := os.WriteFile(rulesPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newTUIHarnessWithConfig(t, func(c *config.Config) { c.RulesFile = rulesPath })
	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"hi Alice"}]}`)
	h.drive(h.m.Init())

	view := h.m.View()
	if !strings.Contains(view, "rules:1 auto") {
		t.Fatalf("header missing auto rules badge:\n%s", view)
	}
	if !strings.Contains(view, "greet-suggest") || !strings.Contains(view, "Hello Alice!") {
		t.Fatalf("detail pane missing suggestion banner:\n%s", view)
	}

	h.sendKey(keyChar("a"))
	if !h.m.composing {
		t.Fatal("composer should focus after accepting suggestion")
	}
	if got := h.m.composer.Value(); got != "Hello Alice!" {
		t.Fatalf("composer=%q, want Hello Alice!", got)
	}

	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	resp := <-ch
	if resp == nil {
		t.Fatal("nil response")
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	var decoded map[string]any
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	content := decoded["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["content"]
	if content != "Hello Alice!" {
		t.Fatalf("content=%v, want Hello Alice!", content)
	}
}

func TestCompletionsQueueTagAndAnswer(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/completions", `{"model":"human-gpt","prompt":"Complete me"}`)
	h.drive(h.m.Init())

	if view := h.m.View(); !strings.Contains(view, "cmpl") {
		t.Fatalf("queue list missing cmpl tag:\n%s", view)
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	for _, chRune := range "done!" {
		h.sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{chRune}})
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})

	resp := <-ch
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), `"text":"done!"`) {
		t.Fatalf("unexpected completions answer (%d): %s", resp.StatusCode, string(body))
	}
}
