package tui

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	tea "github.com/charmbracelet/bubbletea"
)

func TestDetailRendersSortedParamsAndCompactNestedJSON(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/chat/completions", `{
		"model": "human-gpt",
		"temperature": 0.2,
		"max_tokens": 128,
		"metadata": {"env": "qa", "tier": 2},
		"messages": [{"role": "user", "content": "check params"}]
	}`)
	defer func() {
		if h.m.selectedItem() != nil {
			_ = h.c.Discard(t.Context(), h.m.selectedItem().ID)
			(<-ch).Body.Close()
		}
	}()
	h.drive(h.m.Init())

	view := h.m.View()
	want := `Params: max_tokens=128 · metadata={"env":"qa","tier":2} · temperature=0.2`
	if got := formatParamsLine(h.m.detail.Summary.Params); got != want {
		t.Fatalf("formatParamsLine=%q, want %q", got, want)
	}
	if !strings.Contains(view, `Params: max_tokens=128 · metadata={"env":"qa","tier":2}`) || !strings.Contains(view, "temperature=0.2") {
		t.Fatalf("expected params rendered in view:\n%s", view)
	}
}

func TestCollapsibleSystemPromptAndToolsToggle(t *testing.T) {
	h := newTUIHarness(t)
	var sys strings.Builder
	sys.WriteString("Top system rule\n")
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&sys, "Hidden system line %02d\n", i)
	}
	payload := map[string]any{
		"model": "human-gpt",
		"messages": []map[string]string{
			{"role": "system", "content": sys.String()},
			{"role": "user", "content": "ping"},
		},
		"tools": []map[string]any{
			{"type": "function", "function": map[string]any{"name": "tool_a", "description": "desc A"}},
			{"type": "function", "function": map[string]any{"name": "tool_b", "description": "desc B"}},
			{"type": "function", "function": map[string]any{"name": "tool_c", "description": "desc C"}},
			{"type": "function", "function": map[string]any{"name": "tool_d", "description": "desc D"}},
		},
	}
	raw, _ := json.Marshal(payload)
	ch := h.park("/v1/chat/completions", string(raw))
	defer func() {
		if h.m.selectedItem() != nil {
			_ = h.c.Discard(t.Context(), h.m.selectedItem().ID)
			(<-ch).Body.Close()
		}
	}()
	h.drive(h.m.Init())

	collapsed := h.m.View()
	if !strings.Contains(collapsed, "press s to expand") || strings.Contains(collapsed, "Hidden system line 05") {
		t.Fatalf("expected long system prompt collapsed by default:\n%s", collapsed)
	}
	if !strings.Contains(collapsed, "press S to expand") || strings.Contains(collapsed, "desc D") {
		t.Fatalf("expected >3 tools collapsed by default:\n%s", collapsed)
	}

	// Copy still includes the full uncollapsed system prompt.
	if cp := copyRequestDetailText(h.m.detail, false); !strings.Contains(cp, "Hidden system line 05") {
		t.Fatalf("copyRequestDetailText should ignore collapse state, got:\n%s", cp)
	}

	// Toggle system prompt open with 's' and tools open with 'S'.
	h.sendKey(keyChar("s"))
	if !strings.Contains(h.m.View(), "Hidden system line 05") {
		t.Fatalf("expected system prompt expanded after s:\n%s", h.m.View())
	}
	h.sendKey(keyChar("S"))
	if !strings.Contains(h.m.detailBaseContent, "desc D") {
		t.Fatalf("expected tools expanded after S:\n%s", h.m.detailBaseContent)
	}

	// Toggle back closed from detail focus.
	h.sendKey(keyChar("l"))
	h.sendKey(keyChar("s"))
	h.sendKey(keyChar("S"))
	recollapsed := h.m.View()
	if !strings.Contains(recollapsed, "press s to expand") || !strings.Contains(recollapsed, "press S to expand") {
		t.Fatalf("expected s/S to re-collapse from detail focus:\n%s", recollapsed)
	}
}

func TestMultiTurnAutoScrollsToLatestMessage(t *testing.T) {
	h := newTUIHarness(t)
	msgs := make([]map[string]string, 0, 20)
	for i := 1; i <= 18; i++ {
		role := "user"
		if i%2 == 0 {
			role = "assistant"
		}
		msgs = append(msgs, map[string]string{
			"role":    role,
			"content": fmt.Sprintf("Turn %02d message body\nextra line", i),
		})
	}
	msgs = append(msgs, map[string]string{"role": "user", "content": "LATEST_TURN_SENTINEL"})
	raw, _ := json.Marshal(map[string]any{"model": "human-gpt", "messages": msgs})
	ch := h.park("/v1/chat/completions", string(raw))
	defer func() {
		if h.m.selectedItem() != nil {
			_ = h.c.Discard(t.Context(), h.m.selectedItem().ID)
			(<-ch).Body.Close()
		}
	}()
	h.drive(h.m.Init())

	if h.m.viewport.YOffset == 0 {
		t.Fatalf("expected multi-turn conversation to auto-scroll past line 0, lastMsgLine=%d vpH=%d", h.m.lastMsgLine, h.m.viewport.Height)
	}
	if !strings.Contains(h.m.View(), "LATEST_TURN_SENTINEL") {
		t.Fatalf("expected latest turn visible after auto-scroll:\n%s", h.m.View())
	}
}

func TestConfirmModalLiveClientAndTimeoutCountdown(t *testing.T) {
	h := newTUIHarness(t)
	now := time.Unix(1700000100, 0)
	h.m.nowFunc = func() time.Time { return now }

	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"confirm test"}]}`)
	h.drive(h.m.Init())
	id := h.m.pending[0].ID

	// Live waiter is tracked by Queue and exposed via live_client.
	if !h.srv.Queue().HasWaiter(id) || !h.m.pending[0].LiveClient {
		t.Fatalf("expected live waiter true, hasWaiter=%v liveClient=%v", h.srv.Queue().HasWaiter(id), h.m.pending[0].LiveClient)
	}
	if strings.Contains(h.m.View(), "[no client]") {
		t.Fatalf("did not expect [no client] badge while HTTP client is parked:\n%s", h.m.View())
	}

	// Set timeout to 60s and advance clock by 40s -> 20s left countdown shown.
	h.m.settings.RequestTimeoutS = 60
	h.m.pending[0].CreatedAt = float64(now.Add(-40 * time.Second).Unix())
	if view := h.m.View(); !strings.Contains(view, "20s left") {
		t.Fatalf("expected 20s left countdown:\n%s", view)
	}

	// Pressing d opens confirmation modal; pressing n cancels without discarding.
	h.sendKey(keyChar("d"))
	if h.m.modal != modalConfirm {
		t.Fatalf("expected modalConfirm on d, got %v", h.m.modal)
	}
	_, _ = h.m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	assertViewFits(t, "confirm_modal_80x24", h.m.View(), 24)
	if !strings.Contains(h.m.View(), "Discard Request?") {
		t.Fatalf("expected confirmation title:\n%s", h.m.View())
	}
	h.sendKey(keyChar("n"))
	if h.m.modal != modalNone || len(h.m.pending) != 1 {
		t.Fatalf("expected cancel to keep pending request: modal=%v pending=%d", h.m.modal, len(h.m.pending))
	}

	// Repeating confirm key ('d' then 'd') discards and releases client with 503.
	h.sendKey(keyChar("d"))
	h.sendKey(keyChar("d"))
	resp := <-ch
	if resp == nil || resp.StatusCode != 503 {
		t.Fatalf("expected 503 on confirmed discard, got %+v", resp)
	}
	resp.Body.Close()
	if h.srv.Queue().HasWaiter(id) {
		t.Fatal("expected HasWaiter=false after discard")
	}

	// Requeue from History (with confirm) -> pending without live client shows [no client].
	h.sendKey(keyChar("2"))
	h.sendKey(keyChar("R"))
	h.sendKey(keyChar("y"))
	h.sendKey(keyChar("1"))
	if len(h.m.pending) != 1 || h.m.pending[0].LiveClient {
		t.Fatalf("expected requeued pending item with LiveClient=false, got %+v", h.m.pending)
	}
	if !strings.Contains(h.m.View(), "[no client]") {
		t.Fatalf("expected [no client] badge on orphaned requeued item:\n%s", h.m.View())
	}

	// Click confirm:yes zone after pressing d to verify mouse confirm.
	h.sendKey(keyChar("d"))
	_ = h.m.View()
	yesRect, ok := h.m.zones.rectOf("confirm:yes")
	if !ok {
		t.Fatal("missing confirm:yes zone")
	}
	_, cmd := h.m.Update(clickAt(yesRect.x+1, yesRect.y, tea.MouseButtonLeft))
	h.drive(cmd)
	if len(h.m.pending) != 0 {
		t.Fatalf("expected mouse click confirm:yes to discard, pending=%d", len(h.m.pending))
	}
}

func TestComposerExternalEditorAndExpandableHeight(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"edit me"}]}`)
	defer func() {
		if h.m.selectedItem() != nil {
			_ = h.c.Discard(t.Context(), h.m.selectedItem().ID)
			(<-ch).Body.Close()
		}
	}()
	h.drive(h.m.Init())
	id := h.m.pending[0].ID

	// Expand composer via 'z' in Queue normal mode and check bounds at 80x24 and 120x34.
	baseH := h.m.composer.Height()
	for _, sz := range []struct{ w, h int }{{80, 24}, {120, 34}} {
		_, _ = h.m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		if !h.m.composerExpanded {
			h.sendKey(keyChar("z"))
		}
		if !h.m.composerExpanded || h.m.composer.Height() <= baseH {
			t.Fatalf("expected expanded composer taller than %d at %dx%d, got %d", baseH, sz.w, sz.h, h.m.composer.Height())
		}
		if h.m.viewport.Height < 2 {
			t.Fatalf("viewport squashed below 2 lines at %dx%d: %d", sz.w, sz.h, h.m.viewport.Height)
		}
		assertViewFits(t, fmt.Sprintf("expanded_composer_%dx%d", sz.w, sz.h), h.m.View(), sz.h)
	}

	// Alt+z while composing shrinks back.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'z'}, Alt: true})
	if h.m.composerExpanded {
		t.Fatal("expected Alt+z while composing to shrink composer")
	}

	// Simulated editorFinishedMsg with target=composer loads edited reply text.
	tmp := filepath.Join(t.TempDir(), "reply.txt")
	if err := os.WriteFile(tmp, []byte("Line one from editor\nLine two\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, cmd := h.m.Update(editorFinishedMsg{target: "composer", requestID: id, path: tmp})
	h.drive(cmd)
	want := "Line one from editor\nLine two"
	if h.m.drafts[id] != want || h.m.composer.Value() != want {
		t.Fatalf("draft=%q composer=%q, want %q", h.m.drafts[id], h.m.composer.Value(), want)
	}

	// Backwards compatibility: empty target still routes to tool modal rawInput.
	h.m.toolModal.rawInput = textarea.New()
	tmpTool := filepath.Join(t.TempDir(), "args.json")
	if err := os.WriteFile(tmpTool, []byte(`{"x":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, cmd = h.m.Update(editorFinishedMsg{path: tmpTool, fromForm: false})
	h.drive(cmd)
	if !h.m.toolModal.rawMode || h.m.toolModal.rawInput.Value() != `{"x":1}` {
		t.Fatalf("expected empty-target editorFinishedMsg to update tool modal, rawMode=%v val=%q", h.m.toolModal.rawMode, h.m.toolModal.rawInput.Value())
	}
}
