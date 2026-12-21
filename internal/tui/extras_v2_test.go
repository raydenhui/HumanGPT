package tui

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/config"
	"github.com/raydenhui/HumanGPT/internal/store"
)

func TestCharChunkGraceDelayTypoFixAndFlush(t *testing.T) {
	h := newTUIHarness(t)
	h.drive(h.m.Init())

	// Switch to Settings -> set stream_mode=char-chunk and char_grace_ms=500ms (250 -> 350 -> 500 via g).
	h.sendKey(keyChar("4"))
	h.sendKey(keyChar("m")) // word-chunk -> char-chunk
	h.sendKey(keyChar("g")) // 250 -> 350
	h.sendKey(keyChar("g")) // 350 -> 500
	if h.m.settings.StreamMode != "char-chunk" || h.m.settings.CharGraceMS != 500 {
		t.Fatalf("settings=%+v", h.m.settings)
	}
	h.sendKey(keyChar("1"))

	now := time.Unix(1000, 0)
	h.m.nowFunc = func() time.Time { return now }

	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"type carefully"}],"stream":true}`)
	h.drive(h.m.loadRequests(false))
	id := h.m.pending[0].ID

	// Enter composer and type "ab" at t0, typo "z" at t0+50ms.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendKey(keyChar("a"))
	h.sendKey(keyChar("b"))
	now = now.Add(50 * time.Millisecond)
	h.sendKey(keyChar("z"))

	// Typo is still inside the 500ms grace window: nothing streamed yet!
	if got := h.m.locked[id]; got != "" {
		t.Fatalf("expected nothing locked during grace period, got %q", got)
	}

	// Fix typo at t0+200ms before 500ms expires: Backspace 'z', type 'c' (stamped at t0+200ms).
	now = time.Unix(1000, 0).Add(200 * time.Millisecond)
	h.sendKey(tea.KeyMsg{Type: tea.KeyBackspace})
	h.sendKey(keyChar("c"))

	if h.m.composer.Value() != "abc" {
		t.Fatalf("composer=%q, want abc", h.m.composer.Value())
	}

	// Advance to t0+510ms: "ab" (stamped at t0) matures (>=500ms), while "c" needs 190ms (>150ms drive skip).
	now = time.Unix(1000, 0).Add(510 * time.Millisecond)
	_, cmd := h.m.Update(charFlushMsg{requestID: id, seq: h.m.charSeq[id]})
	h.drive(cmd)

	if h.m.locked[id] != "ab" || h.m.composer.Value() != "c" {
		t.Fatalf("after first flush: locked=%q tail=%q", h.m.locked[id], h.m.composer.Value())
	}

	// Submit finishes with "abc" (never saw 'z').
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	resp := <-ch
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if strings.Contains(string(body), `"content":"z"`) {
		t.Fatalf("typo character 'z' leaked into SSE stream:\n%s", string(body))
	}
	if !strings.Contains(string(body), `"content":"ab"`) ||
		!strings.Contains(string(body), `"content":"c"`) {
		t.Fatalf("missing expected characters in SSE stream:\n%s", string(body))
	}
}

func TestCustomErrorModalAndDelay(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"custom err"}]}`)
	h.drive(h.m.Init())

	h.sendKey(keyChar("e"))
	if !strings.Contains(h.m.View(), "[9] Custom status / delay...") {
		t.Fatalf("missing custom option in error modal:\n%s", h.m.View())
	}
	h.sendKey(keyChar("9"))
	if h.m.errorModal.step != errorStepCustom {
		t.Fatal("expected custom error step")
	}

	// Edit code (field 1) and Retry-After (field 3), keep Status 503.
	h.sendKey(tea.KeyMsg{Type: tea.KeyTab})
	h.sendRunes("overloaded")
	h.sendKey(tea.KeyMsg{Type: tea.KeyTab})
	h.sendKey(tea.KeyMsg{Type: tea.KeyTab})
	h.sendKey(tea.KeyMsg{Type: tea.KeyBackspace})
	h.sendRunes("11")
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})

	resp := <-ch
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 503 || resp.Header.Get("Retry-After") != "11" || !strings.Contains(string(body), "overloaded") {
		t.Fatalf("unexpected custom error response: %d retry=%q body=%s", resp.StatusCode, resp.Header.Get("Retry-After"), string(body))
	}
}

func TestSettingsThemeBellTimeoutRulesAndSnippet(t *testing.T) {
	origClip := copyClipboard
	origBell := ringBell
	t.Cleanup(func() {
		copyClipboard = origClip
		ringBell = origBell
	})

	var copied []string
	copyClipboard = func(s string) error {
		copied = append(copied, s)
		return nil
	}
	bellCount := 0
	ringBell = func() { bellCount++ }

	rulesPath := filepath.Join(t.TempDir(), "rules.yaml")
	if err := os.WriteFile(rulesPath, []byte(`
unmatched: wait
rules:
  - name: ping
    mode: auto
    match:
      user_regex: "^ping$"
    reply:
      text: pong one
`), 0o600); err != nil {
		t.Fatal(err)
	}

	h := newTUIHarnessWithConfig(t, func(c *config.Config) { c.RulesFile = rulesPath })
	h.drive(h.m.Init())

	h.sendKey(keyChar("4"))

	// Cycle theme p: dark -> light -> high-contrast.
	h.sendKey(keyChar("p"))
	if h.m.settings.Theme != "light" || h.m.theme.name != "light" {
		t.Fatalf("theme=%s/%s, want light", h.m.settings.Theme, h.m.theme.name)
	}
	h.sendKey(keyChar("p"))
	if h.m.settings.Theme != "high-contrast" || h.m.theme.name != "high-contrast" {
		t.Fatalf("theme=%s/%s, want high-contrast", h.m.settings.Theme, h.m.theme.name)
	}

	// Toggle bell and verify SSE request.created rings it.
	h.sendKey(keyChar("b"))
	if !h.m.settings.Bell {
		t.Fatal("expected bell=true")
	}
	_, _ = h.m.Update(sseEventMsg{ev: client.Event{Type: "request.created", State: store.StatePending}})
	if bellCount != 1 {
		t.Fatalf("bellCount=%d, want 1", bellCount)
	}

	// Edit timeout via 't' modal.
	h.sendKey(keyChar("t"))
	if h.m.modal != modalTimeout {
		t.Fatalf("expected modalTimeout, got %v", h.m.modal)
	}
	h.m.timeoutInput.SetValue("45")
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	if h.m.settings.RequestTimeoutS != 45 || h.srv.Queue().Timeout() != 45*time.Second {
		t.Fatalf("timeout setting=%d queue=%v", h.m.settings.RequestTimeoutS, h.srv.Queue().Timeout())
	}

	// Pause rules with 'u' -> auto rule parks instead of answering.
	h.sendKey(keyChar("u"))
	if !h.m.settings.RulesPaused {
		t.Fatal("expected RulesPaused=true")
	}
	chPaused := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"ping"}]}`)
	h.drive(h.m.loadRequests(false))
	if len(h.m.pending) != 1 {
		t.Fatalf("expected paused rule to park request, got pending=%d", len(h.m.pending))
	}
	_ = h.c.Discard(t.Context(), h.m.pending[0].ID)
	(<-chPaused).Body.Close()

	// Resume rules and reload edited rules.yaml with 'R'.
	h.sendKey(keyChar("u"))
	if err := os.WriteFile(rulesPath, []byte(`
unmatched: wait
rules:
  - name: ping
    mode: auto
    match:
      user_regex: "^ping$"
    reply:
      text: pong reloaded
`), 0o600); err != nil {
		t.Fatal(err)
	}
	h.sendKey(keyChar("R"))
	resp, err := http.Post(h.ts.URL+"/v1/chat/completions", "application/json",
		strings.NewReader(`{"model":"human-gpt","messages":[{"role":"user","content":"ping"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "pong reloaded") {
		t.Fatalf("expected pong reloaded after R, got %s", string(body))
	}

	// Quick snippet modal 'c' -> copy Python snippet with '1'.
	h.sendKey(keyChar("c"))
	if h.m.modal != modalSnippet || !strings.Contains(h.m.View(), "from openai import OpenAI") {
		t.Fatalf("snippet modal missing Python code:\n%s", h.m.View())
	}
	h.sendKey(keyChar("1"))
	if len(copied) != 1 || !strings.Contains(copied[0], "OpenAI(") {
		t.Fatalf("copied=%+v", copied)
	}
}

func TestCopyImagePreviewExportAndResend(t *testing.T) {
	origDir, _ := os.Getwd()
	tmp := t.TempDir()
	_ = os.Chdir(tmp)
	t.Cleanup(func() { _ = os.Chdir(origDir) })

	origClip := copyClipboard
	origOpen := openExternal
	t.Cleanup(func() {
		copyClipboard = origClip
		openExternal = origOpen
	})

	var copied []string
	var opened []string
	copyClipboard = func(s string) error {
		copied = append(copied, s)
		return nil
	}
	openExternal = func(target string) error {
		opened = append(opened, target)
		return nil
	}

	imgURI := makeTestPNGURI(t)
	h := newTUIHarness(t)
	reqBody := fmt.Sprintf(`{"model":"human-gpt","messages":[{"role":"user","content":[{"type":"text","text":"See image"},{"type":"image_url","image_url":{"url":%q}}]}]}`, imgURI)
	ch := h.park("/v1/chat/completions", reqBody)
	h.drive(h.m.Init())

	// Queue view renders inline half-block image preview.
	if !strings.Contains(h.m.View(), "▀") || !strings.Contains(h.m.View(), "png 8x8") {
		t.Fatalf("expected inline image preview in detail:\n%s", h.m.View())
	}

	// 'o' saves inline image and launches external viewer.
	h.sendKey(keyChar("o"))
	if len(opened) != 1 || !strings.HasSuffix(opened[0], ".png") {
		t.Fatalf("opened=%+v", opened)
	}
	_ = os.Remove(opened[0])

	// 'y' copies plain text detail.
	h.sendKey(keyChar("y"))
	if len(copied) != 1 || !strings.Contains(copied[0], "See image") {
		t.Fatalf("copied=%+v", copied)
	}

	// Answer and move to History tab.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendRunes("Looks blue")
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	(<-ch).Body.Close()

	h.sendKey(keyChar("2"))
	if len(h.m.history) != 1 {
		t.Fatalf("expected 1 history item, got %d", len(h.m.history))
	}

	// 'E' opens Export modal -> '1' copies YAML rule, 'E' -> '3' saves replay fixture.
	h.sendKey(keyChar("E"))
	if h.m.modal != modalExport {
		t.Fatalf("expected modalExport, got %v", h.m.modal)
	}
	h.sendKey(keyChar("1"))
	if len(copied) != 2 || !strings.Contains(copied[1], "Looks blue") {
		t.Fatalf("expected exported YAML on clipboard, got %+v", copied)
	}

	h.sendKey(keyChar("E"))
	h.sendKey(keyChar("3"))
	entries, err := os.ReadDir(filepath.Join(tmp, "fixtures"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected 1 replay fixture, got len=%d err=%v", len(entries), err)
	}

	// 'f' resends request into Queue.
	h.sendKey(keyChar("f"))
	h.sendKey(keyChar("1"))
	if len(h.m.pending) != 1 {
		t.Fatalf("expected resent request in Queue, got pending=%d", len(h.m.pending))
	}
	_ = h.c.Discard(t.Context(), h.m.pending[0].ID)
}

func TestSwitchStreamModeInQueueAndSettingsAppliesToParkedRequest(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"park first"}],"stream":true}`)
	defer func() {
		if len(h.m.pending) > 0 {
			_ = h.c.Discard(t.Context(), h.m.pending[0].ID)
		}
		(<-ch).Body.Close()
	}()
	h.drive(h.m.Init())

	if len(h.m.pending) != 1 {
		t.Fatalf("expected 1 pending request, got %d", len(h.m.pending))
	}
	if !strings.Contains(h.m.View(), "Reply (word-chunk") {
		t.Fatalf("expected initial Reply (word-chunk label:\n%s", h.m.View())
	}

	// Press 'm' directly in Queue -> parked request switches immediately to char-chunk.
	h.sendKey(keyChar("m"))
	if got := h.m.effectiveStreamMode(&h.m.pending[0]); got != "char-chunk" {
		t.Fatalf("effectiveStreamMode=%q, want char-chunk", got)
	}
	if h.m.settings.StreamMode != "char-chunk" || !strings.Contains(h.m.View(), "Reply (char-chunk") {
		t.Fatalf("expected parked request view updated to char-chunk:\n%s", h.m.View())
	}

	// Press 'm' again -> once.
	h.sendKey(keyChar("m"))
	if got := h.m.effectiveStreamMode(&h.m.pending[0]); got != "once" {
		t.Fatalf("effectiveStreamMode=%q, want once", got)
	}
	if !strings.Contains(h.m.View(), "Reply (once") {
		t.Fatalf("expected parked request view updated to once:\n%s", h.m.View())
	}

	// Switch in Settings ('4' -> 'm') and go back to Queue ('1') -> applies to already-parked request.
	h.sendKey(keyChar("4"))
	h.sendKey(keyChar("m"))
	h.sendKey(keyChar("1"))
	if got := h.m.effectiveStreamMode(&h.m.pending[0]); got != "word-chunk" {
		t.Fatalf("after Settings m, effectiveStreamMode=%q, want word-chunk", got)
	}
	if !strings.Contains(h.m.View(), "Reply (word-chunk") {
		t.Fatalf("expected parked request view updated to word-chunk:\n%s", h.m.View())
	}
}

func TestInlineLockedComposerHighlightsSpacesAndBlocksEdit(t *testing.T) {
	for _, name := range []string{"dark", "light", "high-contrast"} {
		th := newThemeByName(name)
		if _, noBg := th.sentInline.GetBackground().(lipgloss.NoColor); noBg {
			t.Fatalf("theme %q sentInline must set a background color to highlight spaces", name)
		}
	}

	h := newTUIHarness(t)
	h.drive(h.m.Init())

	// Direct layout check for spaces, blank lines, and wrapping in renderInlineComposer.
	h.m.composing = true
	h.m.composer.SetValue("next")
	h.m.composer.CursorEnd()
	rendered := h.m.renderInlineComposer("Hello ", 30, 4)
	if gotH := lipgloss.Height(rendered); gotH != 4 {
		t.Fatalf("inline composer height=%d, want 4", gotH)
	}
	firstLine := strings.Split(rendered, "\n")[0]
	if !strings.Contains(firstLine, "Hello next") {
		t.Fatalf("expected locked space and editable tail on same line, got %q", firstLine)
	}

	renderedBlank := h.m.renderInlineComposer("Line 1\n\ntail ", 30, 4)
	if gotH := lipgloss.Height(renderedBlank); gotH != 4 {
		t.Fatalf("inline blank composer height=%d, want 4", gotH)
	}
	blankLines := strings.Split(renderedBlank, "\n")
	if !strings.Contains(blankLines[0], "Line 1") || blankLines[1] != " " || !strings.Contains(blankLines[2], "tail next") {
		t.Fatalf("unexpected blank-line inline composer lines: %q", blankLines)
	}

	longLocked := strings.Repeat("word ", 40)
	h.m.composer.SetValue(strings.Repeat("edit ", 20))
	h.m.composer.CursorEnd()
	if gotH := lipgloss.Height(h.m.renderInlineComposer(longLocked, 24, 4)); gotH != 4 {
		t.Fatalf("wrapped inline composer height=%d, want 4", gotH)
	}
	h.m.composing = false
	h.m.composer.Blur()
	h.m.composer.SetValue("")

	// End-to-end char-chunk flow: press 'm' in Queue, configure 300ms grace delay, type & lock "hi ".
	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"inline char-chunk"}],"stream":true}`)
	h.drive(h.m.loadRequests(false))
	id := h.m.pending[0].ID

	// Default CharGraceMS is 250ms; press 'g' once to cycle to 350ms, then switch parked request to char-chunk.
	h.sendKey(keyChar("4"))
	h.sendKey(keyChar("g")) // 250 -> 350
	h.sendKey(keyChar("1"))
	h.sendKey(keyChar("m")) // word-chunk -> char-chunk

	now := time.Unix(2000, 0)
	h.m.nowFunc = func() time.Time { return now }

	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendRunes("hi ")
	now = now.Add(360 * time.Millisecond)
	_, cmd := h.m.Update(charFlushMsg{requestID: id, seq: h.m.charSeq[id]})
	h.drive(cmd)

	if h.m.locked[id] != "hi " || h.m.composer.Value() != "" {
		t.Fatalf("expected 'hi ' locked and editable empty, got locked=%q tail=%q", h.m.locked[id], h.m.composer.Value())
	}

	// Type editable text right after locked space and verify inline display & immutable locked prefix.
	h.sendRunes("there")
	view := h.m.View()
	if strings.Contains(view, "Sent: hi") {
		t.Fatalf("did not expect separate Sent: box:\n%s", view)
	}
	if !strings.Contains(view, "hi there") {
		t.Fatalf("expected inline 'hi there' in composer:\n%s", view)
	}

	for i := 0; i < 10; i++ {
		h.sendKey(tea.KeyMsg{Type: tea.KeyBackspace})
	}
	if h.m.locked[id] != "hi " {
		t.Fatalf("backspace should not edit locked 'hi ', got %q", h.m.locked[id])
	}

	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	resp := <-ch
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(raw), `"content":"hi "`) {
		t.Fatalf("expected streamed 'hi ' chunk in SSE:\n%s", string(raw))
	}
}

func TestWordChunkSwitchToOncePreservesLockedText(t *testing.T) {
	h := newTUIHarness(t)
	h.drive(h.m.Init())

	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"switch mid"}],"stream":true}`)
	h.drive(h.m.loadRequests(false))
	id := h.m.pending[0].ID

	// Lock "Hello" in word-chunk mode.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendRunes("Hello ")
	if h.m.locked[id] != "Hello" {
		t.Fatalf("locked=%q, want Hello", h.m.locked[id])
	}

	// Exit composer, switch mode to once (word-chunk -> char-chunk -> once), re-enter composer and finish typing.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
	h.sendKey(keyChar("m")) // char-chunk
	h.sendKey(keyChar("m")) // once
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendRunes("world!")
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})

	resp := <-ch
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	body := string(raw)
	if !strings.Contains(body, `"content":"Hello"`) || !strings.Contains(body, `"content":" world!"`) {
		t.Fatalf("expected full text preserved across mode switch:\n%s", body)
	}
	row, _ := h.st.GetResponse(id)
	if !strings.Contains(string(row.Answer), `"text":"Hello world!"`) {
		t.Fatalf("stored answer truncated: %s", string(row.Answer))
	}
}

func TestCharChunkDefaultsToNonZeroGrace(t *testing.T) {
	h := newTUIHarness(t)
	h.drive(h.m.Init())
	if h.m.settings.ChunkDelayMS != 0 || h.m.settings.CharGraceMS != 250 {
		t.Fatalf("unexpected defaults: chunkDelay=%d charGrace=%d", h.m.settings.ChunkDelayMS, h.m.settings.CharGraceMS)
	}

	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"grace"}],"stream":true,"stream_mode":"char-chunk"}`)
	defer func() {
		if len(h.m.pending) > 0 {
			_ = h.c.Discard(t.Context(), h.m.pending[0].ID)
		}
		if r := <-ch; r != nil {
			r.Body.Close()
		}
	}()
	h.drive(h.m.loadRequests(false))
	id := h.m.pending[0].ID

	now := time.Unix(3000, 0)
	h.m.nowFunc = func() time.Time { return now }
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendRunes("ab")
	if h.m.locked[id] != "" {
		t.Fatalf("expected characters held during default 250ms grace window, got locked=%q", h.m.locked[id])
	}
}

func TestImageViewerModalZoomCycleOpenAndBounds(t *testing.T) {
	var opened []string
	origOpen := openExternal
	openExternal = func(target string) error {
		opened = append(opened, target)
		return nil
	}
	defer func() { openExternal = origOpen }()

	imgURI := makeTestPNGURI(t)
	h := newTUIHarness(t)
	reqBody := fmt.Sprintf(`{"model":"human-gpt","messages":[{"role":"user","content":[{"type":"text","text":"Inspect both"},{"type":"image_url","image_url":{"url":%q}},{"type":"image_url","image_url":{"url":"https://example.com/second.png"}}]}]}`, imgURI)
	ch := h.park("/v1/chat/completions", reqBody)
	defer func() {
		if len(h.m.pending) > 0 {
			_ = h.c.Discard(t.Context(), h.m.pending[0].ID)
		}
		if resp := <-ch; resp != nil {
			resp.Body.Close()
		}
	}()
	h.drive(h.m.Init())

	for _, sz := range []struct{ w, h int }{{80, 24}, {120, 34}} {
		_, _ = h.m.Update(tea.WindowSizeMsg{Width: sz.w, Height: sz.h})

		// Detail view shows image indicator + inline preview.
		queueView := h.m.View()
		if !strings.Contains(queueView, "[2 img]") || !strings.Contains(queueView, "[images: 2 · v view · o open]") || !strings.Contains(queueView, "▀") {
			t.Fatalf("expected image count badge and inline preview at %dx%d:\n%s", sz.w, sz.h, queueView)
		}

		// Press 'v' to open full Image Viewer modal on image 1/2 (inline PNG).
		h.sendKey(keyChar("v"))
		if h.m.modal != modalImageViewer {
			t.Fatalf("expected modalImageViewer at %dx%d, got %v", sz.w, sz.h, h.m.modal)
		}
		v1 := h.m.View()
		if lipgloss.Height(v1) > sz.h {
			t.Fatalf("image viewer overflowed at %dx%d: got %d\n%s", sz.w, sz.h, lipgloss.Height(v1), v1)
		}
		if !strings.Contains(v1, "Image 1/2") || !strings.Contains(v1, "▀") {
			t.Fatalf("expected Image 1/2 with preview at %dx%d:\n%s", sz.w, sz.h, v1)
		}

		// Cycle right to image 2/2 (remote URL).
		h.sendKey(tea.KeyMsg{Type: tea.KeyRight})
		v2 := h.m.View()
		if lipgloss.Height(v2) > sz.h {
			t.Fatalf("image viewer 2 overflowed at %dx%d: got %d", sz.w, sz.h, lipgloss.Height(v2))
		}
		if !strings.Contains(v2, "Image 2/2") || !strings.Contains(v2, "https://example.com/second.png") {
			t.Fatalf("expected Image 2/2 with remote URL at %dx%d:\n%s", sz.w, sz.h, v2)
		}

		// Cycle left back to 1/2 and press 'o' to open temp PNG externally.
		h.sendKey(tea.KeyMsg{Type: tea.KeyLeft})
		h.sendKey(keyChar("o"))
		if len(opened) == 0 || !strings.HasSuffix(opened[len(opened)-1], ".png") {
			t.Fatalf("expected 'o' inside viewer to open .png file, got %+v", opened)
		}
		_ = os.Remove(opened[len(opened)-1])

		// Esc closes the modal.
		h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
		if h.m.modal == modalImageViewer {
			t.Fatal("expected image viewer closed on Esc")
		}
	}
}

func TestQuickSnippetsByOS(t *testing.T) {
	h := newTUIHarness(t)
	h.drive(h.m.Init())

	_, winCurl := h.m.buildQuickSnippetsForOS("windows")
	if !strings.HasPrefix(winCurl, "curl.exe ") || strings.Contains(winCurl, "'") || !strings.Contains(winCurl, `\"model\"`) {
		t.Fatalf("unexpected windows curl snippet: %q", winCurl)
	}

	_, unixCurl := h.m.buildQuickSnippetsForOS("linux")
	if !strings.HasPrefix(unixCurl, "curl ") || strings.HasPrefix(unixCurl, "curl.exe ") || !strings.Contains(unixCurl, `'Content-Type: application/json'`) {
		t.Fatalf("unexpected unix curl snippet: %q", unixCurl)
	}
}
