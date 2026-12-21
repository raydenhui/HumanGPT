package tui

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestPromptDetailScrollKeyboardAndMouse(t *testing.T) {
	h := newTUIHarness(t)
	var prompt strings.Builder
	for i := 1; i <= 60; i++ {
		fmt.Fprintf(&prompt, "Prompt line %02d\n", i)
	}
	ch := h.park("/v1/chat/completions", fmt.Sprintf(
		`{"model":"human-gpt","messages":[{"role":"user","content":%q}]}`, prompt.String(),
	))
	defer func() {
		if h.m.selectedItem() != nil {
			_ = h.c.Discard(t.Context(), h.m.selectedItem().ID)
			(<-ch).Body.Close()
		}
	}()
	h.drive(h.m.Init())

	view := h.m.View()
	if !strings.Contains(view, "Tab scroll") {
		t.Fatalf("expected scroll indicator in header:\n%s", view)
	}
	if h.m.viewport.YOffset != 0 {
		t.Fatalf("initial YOffset=%d, want 0", h.m.viewport.YOffset)
	}

	// Tab focuses the prompt detail pane so j/down/pgdown/G/g scroll it.
	h.sendKey(tea.KeyMsg{Type: tea.KeyTab})
	if !h.m.detailFocus {
		t.Fatal("expected detailFocus=true after Tab")
	}
	if !strings.Contains(h.m.View(), "SCROLL") {
		t.Fatalf("expected SCROLL badge in focused header:\n%s", h.m.View())
	}

	h.sendKey(tea.KeyMsg{Type: tea.KeyDown})
	h.sendKey(keyChar("j"))
	if h.m.viewport.YOffset < 2 {
		t.Fatalf("expected YOffset >= 2 after down/j, got %d", h.m.viewport.YOffset)
	}

	h.sendKey(keyChar("G"))
	bottom := h.m.viewport.YOffset
	if bottom <= 2 || !strings.Contains(h.m.View(), "Prompt line 60") {
		t.Fatalf("expected bottom line visible after G (YOffset=%d):\n%s", bottom, h.m.View())
	}

	h.sendKey(keyChar("g"))
	if h.m.viewport.YOffset != 0 {
		t.Fatalf("expected YOffset=0 after g, got %d", h.m.viewport.YOffset)
	}

	// Mouse wheel scrolls even without switching focus.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.detailFocus {
		t.Fatal("expected detailFocus=false after Esc")
	}
	_, _ = h.m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
	if h.m.viewport.YOffset == 0 {
		t.Fatal("expected mouse wheel down to scroll viewport")
	}
}

func TestQueueFooterShowsErrorShortcutAt80Cols(t *testing.T) {
	h := newTUIHarness(t)
	_, _ = h.m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	h.drive(h.m.Init())

	view := h.m.View()
	if !strings.Contains(view, "e error") {
		t.Fatalf("expected 'e error' in 80-col footer:\n%s", view)
	}
	if !strings.Contains(view, "t tool") {
		t.Fatalf("expected 't tool' in 80-col footer:\n%s", view)
	}
}

func TestSettingsAPIKeyModalAndLiveEnforcement(t *testing.T) {
	h := newTUIHarness(t)
	h.drive(h.m.Init())

	// Switch to Settings tab.
	h.sendKey(keyChar("4"))
	if !strings.Contains(h.m.View(), "none (any key accepted)") {
		t.Fatalf("expected open mode in Settings:\n%s", h.m.View())
	}

	// Open API key modal with 'a', generate key with Ctrl+G, and save with Enter.
	h.sendKey(keyChar("a"))
	if h.m.modal != modalAPIKey {
		t.Fatalf("expected modalAPIKey after pressing a, got %v", h.m.modal)
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlG})
	generated := h.m.apiKeyInput.Value()
	if !strings.HasPrefix(generated, "sk-humangpt-") {
		t.Fatalf("unexpected generated key: %q", generated)
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	if h.m.modal == modalAPIKey {
		t.Fatal("expected modalAPIKey to close after saving")
	}
	if h.m.meta == nil || h.m.meta.APIKeyMode != "fixed" {
		t.Fatalf("expected header meta fixed, got %+v", h.m.meta)
	}

	// Verify /v1/models rejects unauthorized calls and accepts the configured key.
	rNoKey, err := http.Get(h.ts.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	rNoKey.Body.Close()
	if rNoKey.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 without key, got %d", rNoKey.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodGet, h.ts.URL+"/v1/models", nil)
	req.Header.Set("Authorization", "Bearer "+generated)
	rOK, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	rOK.Body.Close()
	if rOK.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 with configured key, got %d", rOK.StatusCode)
	}

	// Masked by default; 'v' toggles full reveal.
	if strings.Contains(h.m.View(), generated) {
		t.Fatal("expected API key to be masked before pressing v")
	}
	h.sendKey(keyChar("v"))
	if !strings.Contains(h.m.View(), generated) {
		t.Fatalf("expected full API key visible after pressing v:\n%s", h.m.View())
	}

	// Clearing the key restores open mode immediately.
	h.sendKey(keyChar("a"))
	h.m.apiKeyInput.SetValue("")
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	if h.m.meta == nil || h.m.meta.APIKeyMode != "any" {
		t.Fatalf("expected any mode after clearing key, got %+v", h.m.meta)
	}
	rOpen, err := http.Get(h.ts.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	rOpen.Body.Close()
	if rOpen.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 after clearing key, got %d", rOpen.StatusCode)
	}
}

func TestToolModalShowsFullToolAndParamDescriptions(t *testing.T) {
	h := newTUIHarness(t)
	longDesc := "Fetch detailed multi-day meteorological forecast including precipitation probability and wind alerts."
	paramDesc := "Target metropolitan city name with optional country suffix."
	body := fmt.Sprintf(`{
		"model": "human-gpt",
		"messages": [{"role": "user", "content": "Weather?"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "get_weather",
				"description": %q,
				"parameters": {
					"type": "object",
					"required": ["city"],
					"properties": {
						"city": {"type": "string", "description": %q}
					}
				}
			}
		}]
	}`, longDesc, paramDesc)
	ch := h.park("/v1/chat/completions", body)
	defer func() {
		if h.m.selectedItem() != nil {
			_ = h.c.Discard(t.Context(), h.m.selectedItem().ID)
			(<-ch).Body.Close()
		}
	}()
	h.drive(h.m.Init())

	// Queue detail wraps the full tool description instead of truncating.
	detailView := h.m.View()
	if !strings.Contains(detailView, "meteorological") || !strings.Contains(detailView, "wind alerts.") {
		t.Fatalf("expected full tool description in Queue detail:\n%s", detailView)
	}

	// Tool picker displays the full selected tool description & parameter summary.
	h.sendKey(keyChar("t"))
	pickerView := h.m.View()
	if !strings.Contains(pickerView, "Selected: get_weather") || !strings.Contains(pickerView, "wind alerts.") {
		t.Fatalf("expected full tool description in picker:\n%s", pickerView)
	}
	if !strings.Contains(pickerView, "Parameters (1)") || !strings.Contains(pickerView, "city* (string)") {
		t.Fatalf("expected parameters summary in picker:\n%s", pickerView)
	}

	// Tool form shows both full tool description and focused field description even with text entered.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendKey(keyChar("P"))
	formView := h.m.View()
	if !strings.Contains(formView, "wind alerts.") {
		t.Fatalf("expected full tool description in form:\n%s", formView)
	}
	if !strings.Contains(formView, "metropolitan") || !strings.Contains(formView, "suffix.") {
		t.Fatalf("expected focused field description below form inputs:\n%s", formView)
	}
}
