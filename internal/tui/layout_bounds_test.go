package tui

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

func buildLargeToolRequestBody(numTools, descLines, promptLines int) string {
	var prompt strings.Builder
	for i := 1; i <= promptLines; i++ {
		fmt.Fprintf(&prompt, "System instruction line %03d: follow engineering guidelines carefully.\n", i)
	}
	var desc strings.Builder
	for i := 1; i <= descLines; i++ {
		fmt.Fprintf(&desc, "Tutorial paragraph %02d explaining how to call this tool safely.\n", i)
	}
	desc.WriteString("END_OF_LONG_TOOL_DESC")

	type toolParam struct {
		Type        string `json:"type"`
		Description string `json:"description"`
	}
	tools := make([]map[string]any, numTools)
	for i := 0; i < numTools; i++ {
		tools[i] = map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        fmt.Sprintf("tool_%02d", i+1),
				"description": desc.String(),
				"parameters": map[string]any{
					"type":     "object",
					"required": []string{"target"},
					"properties": map[string]toolParam{
						"target": {Type: "string", Description: "Target path or identifier."},
						"mode":   {Type: "string", Description: "Execution mode flag."},
					},
				},
			},
		}
	}
	payload := map[string]any{
		"model": "human-gpt",
		"messages": []map[string]string{
			{"role": "system", "content": prompt.String()},
			{"role": "user", "content": "Run a complex multi-tool check."},
		},
		"tools": tools,
	}
	raw, _ := json.Marshal(payload)
	return string(raw)
}

func assertViewFits(t *testing.T, label, view string, maxH int) {
	t.Helper()
	if got := lipgloss.Height(view); got > maxH {
		t.Fatalf("%s overflowed terminal height: got %d lines, want <= %d\n%s", label, got, maxH, view)
	}
}

func TestToolModalSplitPaneScrollAndBounds(t *testing.T) {
	h := newTUIHarness(t)
	body := buildLargeToolRequestBody(15, 60, 120)
	ch := h.park("/v1/chat/completions", body)
	defer func() {
		if h.m.selectedItem() != nil {
			_ = h.c.Discard(t.Context(), h.m.selectedItem().ID)
			(<-ch).Body.Close()
		}
	}()
	h.drive(h.m.Init())

	for _, sz := range []struct{ w, h int }{{80, 24}, {120, 34}} {
		_, _ = h.m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		assertViewFits(t, fmt.Sprintf("queue_%dx%d", sz.w, sz.h), h.m.View(), sz.h)

		// Open tool picker ('t'): must not overflow, top of tutorial shows, bottom sentinel hidden until scrolled.
		h.sendKey(keyChar("t"))
		pickerTop := h.m.View()
		assertViewFits(t, fmt.Sprintf("picker_top_%dx%d", sz.w, sz.h), pickerTop, sz.h)
		if !strings.Contains(pickerTop, "Selected: tool_01") || !strings.Contains(pickerTop, "Tutorial paragraph 01") {
			t.Fatalf("picker missing right pane header/start at %dx%d:\n%s", sz.w, sz.h, pickerTop)
		}
		if strings.Contains(pickerTop, "END_OF_LONG_TOOL_DESC") {
			t.Fatalf("expected long description to require scrolling at %dx%d", sz.w, sz.h)
		}

		// Tab focuses right description pane, G scrolls to bottom so END_OF_LONG_TOOL_DESC is visible.
		h.sendKey(tea.KeyMsg{Type: tea.KeyTab})
		if !h.m.toolModal.descFocus {
			t.Fatal("expected descFocus=true after Tab")
		}
		h.sendKey(keyChar("G"))
		pickerBot := h.m.View()
		assertViewFits(t, fmt.Sprintf("picker_bot_%dx%d", sz.w, sz.h), pickerBot, sz.h)
		if !strings.Contains(pickerBot, "END_OF_LONG_TOOL_DESC") {
			t.Fatalf("expected END_OF_LONG_TOOL_DESC after G at %dx%d:\n%s", sz.w, sz.h, pickerBot)
		}

		// g scrolls back to top, Tab returns focus to left list, Esc closes picker.
		h.sendKey(keyChar("g"))
		if !strings.Contains(h.m.View(), "Tutorial paragraph 01") {
			t.Fatal("expected top paragraph after g")
		}
		h.sendKey(tea.KeyMsg{Type: tea.KeyTab})
		if h.m.toolModal.descFocus {
			t.Fatal("expected descFocus=false after second Tab")
		}

		// Open form and test PgDn + mouse wheel scrolling without overflow.
		h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
		assertViewFits(t, fmt.Sprintf("form_top_%dx%d", sz.w, sz.h), h.m.View(), sz.h)
		h.sendKey(tea.KeyMsg{Type: tea.KeyPgDown})
		_, _ = h.m.Update(tea.MouseMsg{Button: tea.MouseButtonWheelDown, Action: tea.MouseActionPress})
		if h.m.toolModal.descVP.YOffset == 0 {
			t.Fatal("expected right description viewport to scroll inside tool form")
		}
		assertViewFits(t, fmt.Sprintf("form_scrolled_%dx%d", sz.w, sz.h), h.m.View(), sz.h)

		// Escape back to picker, then Escape to close modal.
		h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
		h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
	}
}

func TestAllViewsAndModalsFitWithinTerminalBounds(t *testing.T) {
	h := newTUIHarness(t)
	body := buildLargeToolRequestBody(12, 40, 120)
	ch := h.park("/v1/chat/completions", body)
	h.drive(h.m.Init())

	// Populate long templates and many models to stress list windowing.
	for i := 0; i < 15; i++ {
		_ = h.c.SaveTemplate(t.Context(), fmt.Sprintf("tpl-%02d", i), "Sample body text")
		_ = h.c.SaveModel(t.Context(), fmt.Sprintf("org/model-%02d", i), "Model description", nil)
	}
	h.drive(h.m.loadTemplates())
	h.drive(h.m.loadSettings())

	// Add a long sent prefix on the pending request to stress lockedBox clamping.
	h.m.locked[h.m.pending[0].ID] = strings.Repeat("word ", 60)

	for _, sz := range []struct{ w, h int }{{80, 24}, {110, 32}} {
		_, _ = h.m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})

		h.sendKey(keyChar("1"))
		assertViewFits(t, fmt.Sprintf("queue_%dx%d", sz.w, sz.h), h.m.View(), sz.h)

		h.sendKey(keyChar("?"))
		assertViewFits(t, fmt.Sprintf("help_%dx%d", sz.w, sz.h), h.m.View(), sz.h)
		h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})

		h.sendKey(keyChar("e"))
		assertViewFits(t, fmt.Sprintf("error_presets_%dx%d", sz.w, sz.h), h.m.View(), sz.h)
		h.sendKey(keyChar("9"))
		assertViewFits(t, fmt.Sprintf("error_custom_%dx%d", sz.w, sz.h), h.m.View(), sz.h)
		h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
		h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})

		h.sendKey(keyChar("T"))
		assertViewFits(t, fmt.Sprintf("tpl_picker_%dx%d", sz.w, sz.h), h.m.View(), sz.h)
		h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})

		h.sendKey(keyChar("3"))
		assertViewFits(t, fmt.Sprintf("templates_%dx%d", sz.w, sz.h), h.m.View(), sz.h)

		h.sendKey(keyChar("4"))
		assertViewFits(t, fmt.Sprintf("settings_%dx%d", sz.w, sz.h), h.m.View(), sz.h)

		h.sendKey(keyChar("c"))
		assertViewFits(t, fmt.Sprintf("snippet_%dx%d", sz.w, sz.h), h.m.View(), sz.h)
		h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
	}

	_ = h.c.Discard(t.Context(), h.m.pending[0].ID)
	(<-ch).Body.Close()
}
