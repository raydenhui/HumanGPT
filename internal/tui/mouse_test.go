package tui

import (
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func clickAt(x, y int, btn tea.MouseButton) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Button: btn, Action: tea.MouseActionPress}
}

func dragAt(x, y int) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionMotion}
}

func releaseAt(x, y int) tea.MouseMsg {
	return tea.MouseMsg{X: x, Y: y, Button: tea.MouseButtonLeft, Action: tea.MouseActionRelease}
}

func findTokenInRect(view, token string, r rect) (int, int, bool) {
	lines := strings.Split(view, "\n")
	for y := r.y; y < r.y+r.h && y < len(lines); y++ {
		plain := ansi.Strip(lines[y])
		off := 0
		for {
			idx := strings.Index(plain[off:], token)
			if idx < 0 {
				break
			}
			absIdx := off + idx
			col := lipgloss.Width(plain[:absIdx])
			if r.contains(col, y) {
				return col, y, true
			}
			off = absIdx + len(token)
		}
	}
	return 0, 0, false
}

func TestZoneManagerScanStripsMarkersAndMapsNestedRects(t *testing.T) {
	zm := newZoneManager()
	zm.beginFrame()

	innerBtn := zm.mark("modal:btn", lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Render("OK"))
	outerContent := "中文 " + innerBtn + " end"
	modal := zm.mark("modal:box", lipgloss.NewStyle().Border(lipgloss.NormalBorder()).Padding(0, 1).Render(outerContent))
	placed := lipgloss.Place(30, 7, lipgloss.Center, lipgloss.Center, modal)

	clean := zm.scan(placed)
	if strings.Contains(clean, "\x1b[900") || strings.Contains(clean, "zOK") {
		t.Fatalf("zone markers leaked into scanned output:\n%q", clean)
	}

	boxRect, ok := zm.rectOf("modal:box")
	if !ok || boxRect.w < 10 || boxRect.h != 3 {
		t.Fatalf("unexpected modal:box rect: ok=%v rect=%+v", ok, boxRect)
	}
	btnRect, ok := zm.rectOf("modal:btn")
	if !ok || btnRect.w != 2 || btnRect.h != 1 {
		t.Fatalf("unexpected modal:btn rect: ok=%v rect=%+v", ok, btnRect)
	}
	// CJK "中文 " occupies 5 columns after border+padding; verify button rect sits right after it.
	if btnRect.x <= boxRect.x+5 || btnRect.y != boxRect.y+1 {
		t.Fatalf("btnRect %+v not positioned properly inside boxRect %+v", btnRect, boxRect)
	}
	// Innermost zone wins hit-testing over outer container.
	if hit := zm.hit(btnRect.x, btnRect.y, "modal:"); hit != "modal:btn" {
		t.Fatalf("hit=%q, want modal:btn", hit)
	}
	if hit := zm.hit(boxRect.x+2, boxRect.y+1, "modal:"); hit != "modal:box" {
		t.Fatalf("hit=%q, want modal:box", hit)
	}
}

func TestTextSelectionExtractAndHighlight(t *testing.T) {
	r := lipgloss.NewRenderer(io.Discard)
	r.SetColorProfile(termenv.ANSI)
	hl := r.NewStyle().Reverse(true)
	colored := r.NewStyle().Foreground(lipgloss.Color("2")).Render("Hello 世界!")
	content := "First line\n" + colored + "\nThird line"

	// Single-line forward extraction.
	got := extractSelectedText(content, textPos{line: 0, col: 6}, textPos{line: 0, col: 10})
	if got != "line" {
		t.Fatalf("single-line extract=%q, want %q", got, "line")
	}

	// Reverse drag with multi-line + CJK wide characters.
	sel := textSelection{
		target: selDetail,
		anchor: textPos{line: 2, col: 5},
		focus:  textPos{line: 1, col: 6},
	}
	start, end := sel.bounds()
	multi := extractSelectedText(content, start, end)
	if multi != "世界!\nThird" {
		t.Fatalf("multi-line extract=%q, want %q", multi, "世界!\nThird")
	}

	// Highlighting preserves plain text and avoids corrupting ANSI layout width.
	highlighted := applyTextSelection(content, start, end, hl)
	if ansi.Strip(highlighted) != ansi.Strip(content) {
		t.Fatalf("highlighting altered plain text:\ngot:  %q\nwant: %q", ansi.Strip(highlighted), ansi.Strip(content))
	}
	if !strings.Contains(highlighted, "\x1b[7m") {
		t.Fatalf("expected reverse-video ANSI highlight in output: %q", highlighted)
	}
}

func TestMouseClickTabsListsComposerAndFooter(t *testing.T) {
	h := newTUIHarness(t)
	ch1 := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"First request"}]}`)
	ch2 := h.park("/v1/chat/completions", `{
		"model": "human-gpt",
		"messages": [{"role": "user", "content": "Second request"}],
		"tools": [{"type": "function", "function": {"name": "ping", "parameters": {"type": "object"}}}]
	}`)
	var drained1, drained2 bool
	defer func() {
		for _, it := range h.m.pending {
			_ = h.c.Discard(t.Context(), it.ID)
		}
		if !drained1 {
			if resp := <-ch1; resp != nil {
				resp.Body.Close()
			}
		}
		if !drained2 {
			if resp := <-ch2; resp != nil {
				resp.Body.Close()
			}
		}
	}()
	h.drive(h.m.Init())
	// Render once to populate zones.
	_ = h.m.View()

	// Click Settings tab ('4 Settings'), then History ('2 History'), then back to Queue ('1 Queue').
	rTab3, ok := h.m.zones.rectOf("tab:3")
	if !ok {
		t.Fatal("missing tab:3 zone")
	}
	_, cmd := h.m.Update(clickAt(rTab3.x+1, rTab3.y, tea.MouseButtonLeft))
	h.drive(cmd)
	if h.m.activeTab != tabSettings {
		t.Fatalf("activeTab=%d, want tabSettings", h.m.activeTab)
	}

	_ = h.m.View()
	rTab0, _ := h.m.zones.rectOf("tab:0")
	_, cmd = h.m.Update(clickAt(rTab0.x+1, rTab0.y, tea.MouseButtonLeft))
	h.drive(cmd)
	if h.m.activeTab != tabQueue {
		t.Fatalf("activeTab=%d, want tabQueue", h.m.activeTab)
	}

	// Click second row in Queue list to select it.
	_ = h.m.View()
	rRow1, ok := h.m.zones.rectOf("list:1")
	if !ok {
		t.Fatal("missing list:1 zone")
	}
	_, cmd = h.m.Update(clickAt(rRow1.x+2, rRow1.y, tea.MouseButtonLeft))
	h.drive(cmd)
	if h.m.pendingIdx != 1 {
		t.Fatalf("pendingIdx=%d, want 1", h.m.pendingIdx)
	}

	// Click footer 'tool' button to open tool modal, then click footer 'esc' to close.
	_ = h.m.View()
	rToolBtn, ok := h.m.zones.rectOf("footer:tool")
	if !ok {
		t.Fatal("missing footer:tool zone")
	}
	_, cmd = h.m.Update(clickAt(rToolBtn.x+1, rToolBtn.y, tea.MouseButtonLeft))
	h.drive(cmd)
	if h.m.modal != modalTool {
		t.Fatal("expected tool modal open after clicking footer tool button")
	}

	_ = h.m.View()
	rEscBtn, ok := h.m.zones.rectOf("footer:esc")
	if !ok {
		t.Fatal("missing footer:esc zone")
	}
	_, cmd = h.m.Update(clickAt(rEscBtn.x+1, rEscBtn.y, tea.MouseButtonLeft))
	h.drive(cmd)
	if h.m.modal == modalTool {
		t.Fatal("expected tool modal closed after clicking footer esc")
	}

	// Click composer area to focus and type an answer, then click footer 'send'.
	_ = h.m.View()
	rComp, ok := h.m.zones.rectOf("detail:composer")
	if !ok {
		t.Fatal("missing detail:composer zone")
	}
	_, cmd = h.m.Update(clickAt(rComp.x+2, rComp.y+1, tea.MouseButtonLeft))
	h.drive(cmd)
	if !h.m.composing {
		t.Fatal("expected composing=true after clicking composer")
	}
	h.sendRunes("Mouse reply")
	_ = h.m.View()
	rSend, ok := h.m.zones.rectOf("footer:send")
	if !ok {
		t.Fatal("missing footer:send zone")
	}
	_, cmd = h.m.Update(clickAt(rSend.x+1, rSend.y, tea.MouseButtonLeft))
	h.drive(cmd)

	// Drain one response and verify our reply was sent.
	select {
	case resp := <-ch2:
		drained2 = true
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !strings.Contains(string(raw), "Mouse reply") {
			t.Fatalf("unexpected response body: %s", raw)
		}
	case resp := <-ch1:
		drained1 = true
		raw, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !strings.Contains(string(raw), "Mouse reply") {
			t.Fatalf("unexpected response body: %s", raw)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for mouse-submitted reply")
	}
}

func TestMouseClickModalsAndOutsideDismiss(t *testing.T) {
	origClip := copyClipboard
	t.Cleanup(func() { copyClipboard = origClip })
	var copied []string
	copyClipboard = func(s string) error {
		copied = append(copied, s)
		return nil
	}

	h := newTUIHarness(t)
	now := time.Unix(1700000000, 0)
	h.m.nowFunc = func() time.Time { return now }

	ch := h.park("/v1/chat/completions", weatherToolsBody)
	defer func() {
		if len(h.m.pending) > 0 {
			_ = h.c.Discard(t.Context(), h.m.pending[0].ID)
		}
		if resp := <-ch; resp != nil {
			resp.Body.Close()
		}
	}()
	h.drive(h.m.Init())

	// Open tool modal, click second tool, then double-click it to enter form.
	h.sendKey(keyChar("t"))
	_ = h.m.View()
	rItem1, ok := h.m.zones.rectOf("tool:item:1")
	if !ok {
		t.Fatal("missing tool:item:1 zone")
	}
	_, cmd := h.m.Update(clickAt(rItem1.x+1, rItem1.y, tea.MouseButtonLeft))
	h.drive(cmd)
	if h.m.toolModal.pickerIdx != 1 || h.m.toolModal.step != toolStepPicker {
		t.Fatalf("pickerIdx=%d step=%d", h.m.toolModal.pickerIdx, h.m.toolModal.step)
	}
	now = now.Add(150 * time.Millisecond)
	_, cmd = h.m.Update(clickAt(rItem1.x+1, rItem1.y, tea.MouseButtonLeft))
	h.drive(cmd)
	if h.m.toolModal.step != toolStepForm {
		t.Fatalf("expected double-click to open form, step=%d", h.m.toolModal.step)
	}

	// Click back into picker via outside modal box (acts like Esc), then click outside picker to close modal.
	_ = h.m.View()
	rBox, ok := h.m.zones.rectOf("modal:box")
	if !ok || rBox.x == 0 {
		t.Fatalf("unexpected modal:box rect: ok=%v %+v", ok, rBox)
	}
	_, cmd = h.m.Update(clickAt(0, rBox.y, tea.MouseButtonLeft))
	h.drive(cmd)
	if h.m.modal != modalTool || h.m.toolModal.step != toolStepPicker {
		t.Fatalf("expected outside click from form to return to picker: modal=%v step=%d", h.m.modal, h.m.toolModal.step)
	}
	_ = h.m.View()
	rBox, _ = h.m.zones.rectOf("modal:box")
	_, cmd = h.m.Update(clickAt(0, rBox.y, tea.MouseButtonLeft))
	h.drive(cmd)
	if h.m.modal == modalTool {
		t.Fatal("expected outside click from picker to close tool modal")
	}

	// Switch to Settings -> open snippet modal -> click Python snippet to copy.
	h.sendKey(keyChar("4"))
	_ = h.m.View()
	rSnip, ok := h.m.zones.rectOf("set:snippet")
	if !ok {
		t.Fatal("missing set:snippet zone")
	}
	_, cmd = h.m.Update(clickAt(rSnip.x+1, rSnip.y, tea.MouseButtonLeft))
	h.drive(cmd)
	if h.m.modal != modalSnippet {
		t.Fatal("expected snippet modal open after clicking set:snippet")
	}
	_ = h.m.View()
	rPy, ok := h.m.zones.rectOf("snippet:py")
	if !ok {
		t.Fatal("missing snippet:py zone")
	}
	_, cmd = h.m.Update(clickAt(rPy.x+1, rPy.y, tea.MouseButtonLeft))
	h.drive(cmd)
	if h.m.modal == modalSnippet || len(copied) != 1 || !strings.Contains(copied[0], "OpenAI(") {
		t.Fatalf("modal=%v copied=%+v", h.m.modal, copied)
	}
}

func TestMouseDragHighlightAndCopyWithYAndRightClick(t *testing.T) {
	origClip := copyClipboard
	t.Cleanup(func() { copyClipboard = origClip })
	var copied []string
	copyClipboard = func(s string) error {
		copied = append(copied, s)
		return nil
	}

	h := newTUIHarness(t)
	body := fmt.Sprintf(`{
		"model": "human-gpt",
		"messages": [{"role": "user", "content": "ALPHA_UNIQUE_TOKEN and BETA_TOKEN"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "lookup",
				"description": "TOOL_DESC_SELECT_ME extra details",
				"parameters": {"type": "object", "properties": {"q": {"type": "string"}}}
			}
		}]
	}`)
	ch := h.park("/v1/chat/completions", body)
	defer func() {
		if len(h.m.pending) > 0 {
			_ = h.c.Discard(t.Context(), h.m.pending[0].ID)
		}
		if resp := <-ch; resp != nil {
			resp.Body.Close()
		}
	}()
	h.drive(h.m.Init())

	// Find exact screen coordinates of ALPHA_UNIQUE_TOKEN inside detail:vp.
	view := h.m.View()
	vpRect, ok := h.m.zones.rectOf("detail:vp")
	if !ok {
		t.Fatal("missing detail:vp zone")
	}
	targetX, targetY, found := findTokenInRect(view, "ALPHA_UNIQUE_TOKEN", vpRect)
	if !found {
		t.Fatalf("failed to locate ALPHA_UNIQUE_TOKEN inside detail:vp %+v", vpRect)
	}

	// Drag across ALPHA_UNIQUE_TOKEN and release: selection stays active, NOT copied yet.
	_, _ = h.m.Update(clickAt(targetX, targetY, tea.MouseButtonLeft))
	_, _ = h.m.Update(dragAt(targetX+len("ALPHA_UNIQUE_TOKEN"), targetY))
	_, _ = h.m.Update(releaseAt(targetX+len("ALPHA_UNIQUE_TOKEN"), targetY))
	if !h.m.selection.active() || h.m.selection.dragging {
		t.Fatalf("expected active non-dragging selection, got %+v", h.m.selection)
	}
	if len(copied) != 0 {
		t.Fatalf("selection should not auto-copy on release, got %+v", copied)
	}
	if !strings.Contains(h.m.View(), "copy selection") {
		t.Fatalf("expected copy selection hint in footer while active:\n%s", h.m.View())
	}

	// Pressing 'y' copies selected text and clears highlight.
	h.sendKey(keyChar("y"))
	if h.m.selection.active() || len(copied) != 1 || copied[0] != "ALPHA_UNIQUE_TOKEN" {
		t.Fatalf("after y: active=%v copied=%+v", h.m.selection.active(), copied)
	}

	// Open tool modal and drag-select inside tool description, then test Esc clear and right-click copy.
	h.sendKey(keyChar("t"))
	toolView := h.m.View()
	descRect, ok := h.m.zones.rectOf("tool:desc")
	if !ok {
		t.Fatal("missing tool:desc zone")
	}
	targetX, targetY, found = findTokenInRect(toolView, "TOOL_DESC_SELECT_ME", descRect)
	if !found {
		t.Fatalf("failed to locate TOOL_DESC_SELECT_ME inside tool:desc %+v", descRect)
	}

	// Drag-select and press Esc: clears selection without closing the tool modal.
	_, _ = h.m.Update(clickAt(targetX, targetY, tea.MouseButtonLeft))
	_, _ = h.m.Update(dragAt(targetX+len("TOOL_DESC_SELECT_ME"), targetY))
	_, _ = h.m.Update(releaseAt(targetX+len("TOOL_DESC_SELECT_ME"), targetY))
	h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.selection.active() || h.m.modal != modalTool {
		t.Fatalf("Esc should clear selection without closing modal: sel=%+v modal=%v", h.m.selection, h.m.modal)
	}

	// Drag-select again and right-click: copies exact text and clears highlight.
	_, _ = h.m.Update(clickAt(targetX, targetY, tea.MouseButtonLeft))
	_, _ = h.m.Update(dragAt(targetX+len("TOOL_DESC_SELECT_ME"), targetY))
	_, _ = h.m.Update(releaseAt(targetX+len("TOOL_DESC_SELECT_ME"), targetY))
	_, cmd := h.m.Update(clickAt(targetX+2, targetY, tea.MouseButtonRight))
	h.drive(cmd)
	if h.m.selection.active() || len(copied) != 2 || copied[1] != "TOOL_DESC_SELECT_ME" {
		t.Fatalf("after right-click: active=%v copied=%+v", h.m.selection.active(), copied)
	}
}
