package tui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/openai"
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
	for i := 0; i < 25; i++ {
		_ = h.c.SaveTemplate(t.Context(), fmt.Sprintf("tpl-%02d", i), "Sample body text\nsecond line")
		_ = h.c.SaveModel(t.Context(), fmt.Sprintf("org/model-%02d", i), "Model description\nextra line", nil)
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

func TestHistoryAndQueueListPaginationAndBounds(t *testing.T) {
	h := newTUIHarness(t)

	// Populate 25 completed requests in History with multiline + wide CJK snippets.
	for i := 0; i < 25; i++ {
		prompt := fmt.Sprintf("hist-item-%02d 你好世界測試長字串這裡有多餘的寬字元\nsecond line\tmore details %02d", i, i)
		body, _ := json.Marshal(map[string]any{
			"model":    "human-gpt",
			"messages": []map[string]string{{"role": "user", "content": prompt}},
		})
		ch := h.park("/v1/chat/completions", string(body))
		items, err := h.c.ListRequests(t.Context(), false, "", 10)
		if err != nil || len(items) == 0 {
			t.Fatalf("failed to list parked history setup request %d: %v", i, err)
		}
		if i%2 == 0 {
			if err := h.c.Answer(t.Context(), items[0].ID, client.AnswerInput{Text: fmt.Sprintf("answer-%02d", i)}); err != nil {
				t.Fatalf("answer failed: %v", err)
			}
		} else {
			if err := h.c.Discard(t.Context(), items[0].ID); err != nil {
				t.Fatalf("discard failed: %v", err)
			}
		}
		if resp := <-ch; resp != nil {
			resp.Body.Close()
		}
	}

	// Also park 15 pending requests in Queue with multiline + wide CJK snippets.
	var pendingChans []<-chan *http.Response
	for i := 0; i < 15; i++ {
		prompt := fmt.Sprintf("queue-item-%02d 測試中文寬度邊界與多行換行\nline2", i)
		body, _ := json.Marshal(map[string]any{
			"model":    "human-gpt",
			"messages": []map[string]string{{"role": "user", "content": prompt}},
		})
		ch := make(chan *http.Response, 1)
		go func(payload string) {
			resp, err := http.Post(h.ts.URL+"/v1/chat/completions", "application/json", strings.NewReader(payload))
			if err != nil {
				ch <- nil
				return
			}
			ch <- resp
		}(string(body))
		pendingChans = append(pendingChans, ch)
		deadline := time.Now().Add(2 * time.Second)
		for {
			if n, _ := h.st.CountPending(); n >= i+1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("pending request %d never appeared in store", i)
			}
			time.Sleep(5 * time.Millisecond)
		}
	}
	defer func() {
		for _, it := range h.m.pending {
			_ = h.c.Discard(t.Context(), it.ID)
		}
		for _, ch := range pendingChans {
			if resp := <-ch; resp != nil {
				resp.Body.Close()
			}
		}
	}()

	h.drive(h.m.Init())

	for _, sz := range []struct{ w, h int }{{80, 24}, {100, 28}, {120, 34}} {
		_, _ = h.m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})

		// Tab 2 History: start at index 0 cleanly bounded.
		h.sendKey(keyChar("2"))
		for h.m.historyIdx > 0 {
			h.sendKey(keyChar("k"))
		}
		histTop := h.m.View()
		assertViewFits(t, fmt.Sprintf("history_top_%dx%d", sz.w, sz.h), histTop, sz.h)
		if !strings.Contains(histTop, "HumanGPT") {
			t.Fatalf("history top header overflowed off screen at %dx%d:\n%s", sz.w, sz.h, histTop)
		}
		if !strings.Contains(histTop, "HISTORY (25)") {
			t.Fatalf("expected HISTORY (25) header at %dx%d:\n%s", sz.w, sz.h, histTop)
		}

		// Scroll down 15 items with 'j': top header remains intact and selected item is visible.
		for i := 0; i < 15; i++ {
			h.sendKey(keyChar("j"))
		}
		histMid := h.m.View()
		assertViewFits(t, fmt.Sprintf("history_mid_%dx%d", sz.w, sz.h), histMid, sz.h)
		if !strings.Contains(histMid, "HumanGPT") {
			t.Fatalf("history mid header overflowed off screen at %dx%d:\n%s", sz.w, sz.h, histMid)
		}
		if sel := h.m.selectedItem(); sel == nil || !strings.Contains(histMid, shortID(sel.ID)) {
			t.Fatalf("expected scrolled history item to be visible at %dx%d", sz.w, sz.h)
		}

		// Scroll all the way to the bottom of History.
		for i := 0; i < 15; i++ {
			h.sendKey(keyChar("j"))
		}
		histBot := h.m.View()
		assertViewFits(t, fmt.Sprintf("history_bot_%dx%d", sz.w, sz.h), histBot, sz.h)
		if !strings.Contains(histBot, "HumanGPT") {
			t.Fatalf("history bottom header overflowed off screen at %dx%d:\n%s", sz.w, sz.h, histBot)
		}

		// Filter active ('/') on History must not overflow narrow or wide screens.
		h.sendKey(keyChar("/"))
		histFilter := h.m.View()
		assertViewFits(t, fmt.Sprintf("history_filter_%dx%d", sz.w, sz.h), histFilter, sz.h)
		if !strings.Contains(histFilter, "HumanGPT") {
			t.Fatalf("history filter header overflowed off screen at %dx%d:\n%s", sz.w, sz.h, histFilter)
		}
		h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})

		// Detail scroll focus ('Tab') on History.
		h.sendKey(tea.KeyMsg{Type: tea.KeyTab})
		assertViewFits(t, fmt.Sprintf("history_detail_focus_%dx%d", sz.w, sz.h), h.m.View(), sz.h)
		h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})

		// Export modal ('E') on History.
		h.sendKey(keyChar("E"))
		assertViewFits(t, fmt.Sprintf("history_export_%dx%d", sz.w, sz.h), h.m.View(), sz.h)
		h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})

		// Tab 1 Queue with 15 pending items + filter active.
		h.sendKey(keyChar("1"))
		queueView := h.m.View()
		assertViewFits(t, fmt.Sprintf("queue_15_%dx%d", sz.w, sz.h), queueView, sz.h)
		if !strings.Contains(queueView, "HumanGPT") || !strings.Contains(queueView, "QUEUE (15)") {
			t.Fatalf("queue header overflowed or missing count at %dx%d:\n%s", sz.w, sz.h, queueView)
		}
		h.sendKey(keyChar("/"))
		assertViewFits(t, fmt.Sprintf("queue_filter_%dx%d", sz.w, sz.h), h.m.View(), sz.h)
		h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
	}
}

func TestWrapTextDisplayWidthCJKAndEmoji(t *testing.T) {
	samples := []string{
		"你好世界測試長字串這裡有多餘的寬字元與 English words 😀🚀✨ 混排文字",
		"supercalifragilisticexpialidocious 中文接續",
		"hello world   multiple spaces",
	}
	for _, s := range samples {
		wrapped := wrapText(s, 18)
		for _, line := range strings.Split(wrapped, "\n") {
			if w := lipgloss.Width(line); w > 18 {
				t.Fatalf("wrapped line width %d > 18 for %q: line=%q", w, s, line)
			}
		}
	}
}

func TestCopyRequestDetailTextIncludesToolCallsAndImages(t *testing.T) {
	det := &client.RequestDetail{
		Summary: openai.Summary{
			Messages: []openai.Message{
				{
					Role:   "user",
					Text:   "Look at this",
					Images: []string{"https://example.com/cat.png", "data:image/png;base64,AAAA"},
				},
				{
					Role:      "assistant",
					ToolCalls: []openai.ToolCall{{ID: "call_1", Name: "get_weather", Arguments: `{"city":"Paris"}`}},
				},
				{
					Role:       "tool",
					ToolCallID: "call_1",
					Text:       `{"temp":20}`,
				},
			},
		},
		Response: json.RawMessage(`{"id":"chatcmpl-1"}`),
	}
	got := copyRequestDetailText(det, false)
	for _, want := range []string{
		"Look at this",
		"[image: https://example.com/cat.png]",
		"[image: inline data URI (",
		`-> get_weather({"city":"Paris"}) [id=call_1]`,
		"[tool call=call_1]",
		`{"temp":20}`,
		"[response]",
		`"chatcmpl-1"`,
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("copied detail missing %q:\n%s", want, got)
		}
	}
}
