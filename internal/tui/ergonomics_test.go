package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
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
