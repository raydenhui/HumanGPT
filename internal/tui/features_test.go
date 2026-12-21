package tui

import (
	"encoding/json"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestReasoningModalAndDraftSubmission(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"reason please"}]}`)
	defer func() {
		if h.m.selectedItem() != nil {
			_ = h.c.Discard(t.Context(), h.m.selectedItem().ID)
			if r := <-ch; r != nil {
				r.Body.Close()
			}
		}
	}()
	h.drive(h.m.Init())
	id := h.m.pending[0].ID

	// Open reasoning modal with R in Queue normal mode, verify 80x24 bounds.
	_, _ = h.m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	h.sendKey(keyChar("R"))
	if h.m.modal != modalReasoning {
		t.Fatalf("expected modalReasoning after R, got %v", h.m.modal)
	}
	assertViewFits(t, "reasoning_modal_80x24", h.m.View(), 24)

	// Type reasoning trace and save via Ctrl+S.
	for _, r := range "Step 1: check." {
		h.sendKey(runeKey(r))
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if h.m.modal != modalNone {
		t.Fatalf("expected modal closed after Ctrl+S, got %v", h.m.modal)
	}
	if got := h.m.reasoningDrafts[id]; got != "Step 1: check." {
		t.Fatalf("reasoningDrafts[%s]=%q, want %q", id, got, "Step 1: check.")
	}
	if !strings.Contains(h.m.View(), "Reasoning (14 chars)") {
		t.Fatalf("expected reasoning badge above composer:\n%s", h.m.View())
	}

	// Open composer via Enter, verify Ctrl+R reopens reasoning modal, cancel with Esc.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlR})
	if h.m.modal != modalReasoning {
		t.Fatalf("expected Ctrl+R in composer to open modalReasoning, got %v", h.m.modal)
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
	if h.m.modal != modalNone || !h.m.composing {
		t.Fatalf("expected Esc to return to composing, modal=%v composing=%v", h.m.modal, h.m.composing)
	}

	// Type final reply and send via Ctrl+S; verify reasoning_content reaches HTTP client.
	for _, r := range "Answer." {
		h.sendKey(runeKey(r))
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	resp := <-ch
	if resp == nil || resp.StatusCode != 200 {
		t.Fatalf("unexpected HTTP response: %+v", resp)
	}
	defer resp.Body.Close()
	var doc struct {
		Choices []struct {
			Message struct {
				Content          string `json:"content"`
				ReasoningContent string `json:"reasoning_content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		t.Fatal(err)
	}
	if len(doc.Choices) != 1 || doc.Choices[0].Message.Content != "Answer." || doc.Choices[0].Message.ReasoningContent != "Step 1: check." {
		t.Fatalf("unexpected response message: %+v", doc.Choices)
	}
	if _, ok := h.m.reasoningDrafts[id]; ok {
		t.Fatalf("expected reasoning draft cleared after send, still %q", h.m.reasoningDrafts[id])
	}
}

func TestModelEditorCapabilitiesAndBounds(t *testing.T) {
	h := newTUIHarness(t)
	h.drive(h.m.Init())
	_, _ = h.m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	h.sendKey(keyChar("4"))
	h.sendKey(keyChar("e"))
	if h.m.modal != modalModelEditor || h.m.modelFieldIdx != 1 {
		t.Fatalf("expected modalModelEditor on field 1, got modal=%v field=%d", h.m.modal, h.m.modelFieldIdx)
	}
	assertViewFits(t, "model_editor_80x24", h.m.View(), 24)

	// Set description, pricing JSON, max context 32000, toggle vision=false and tools=false.
	h.sendRunes("Text only model")
	h.sendKey(tea.KeyMsg{Type: tea.KeyTab}) // field 2: pricing
	h.sendRunes(`{"input":"0"}`)
	h.sendKey(tea.KeyMsg{Type: tea.KeyTab}) // field 3: context
	h.m.modelCtxInput.SetValue("32000")
	h.sendKey(tea.KeyMsg{Type: tea.KeyTab}) // field 4: vision
	h.sendKey(tea.KeyMsg{Type: tea.KeySpace})
	h.sendKey(tea.KeyMsg{Type: tea.KeyTab}) // field 5: tools
	h.sendKey(tea.KeyMsg{Type: tea.KeySpace})
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})

	if len(h.m.models) == 0 {
		t.Fatal("expected models loaded")
	}
	m0 := h.m.models[0]
	if m0.Description != "Text only model" || m0.MaxModelLen != 32000 || m0.SupportsVision {
		t.Fatalf("unexpected model after edit: %+v", m0)
	}
	if m0.Capabilities == nil || m0.Capabilities.Vision || m0.Capabilities.ToolUse {
		t.Fatalf("unexpected capabilities after edit: %+v", m0.Capabilities)
	}
	view := h.m.View()
	if !strings.Contains(view, "[32k]") {
		t.Fatalf("expected [32k] tag on Settings model row:\n%s", view)
	}
}

func TestParallelToolCallsFalseBlocksSecondCall(t *testing.T) {
	h := newTUIHarness(t)
	body := `{"model":"human-gpt","parallel_tool_calls":false,"messages":[{"role":"user","content":"call one"}],"tools":[{"type":"function","function":{"name":"lookup","description":"Find info","parameters":{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}}}]}`
	ch := h.park("/v1/chat/completions", body)
	defer func() {
		if h.m.selectedItem() != nil {
			_ = h.c.Discard(t.Context(), h.m.selectedItem().ID)
			if r := <-ch; r != nil {
				r.Body.Close()
			}
		}
	}()
	h.drive(h.m.Init())
	id := h.m.pending[0].ID

	h.sendKey(keyChar("t"))
	if h.m.modal != modalTool || !h.m.toolModal.singleCall {
		t.Fatalf("expected modalTool with singleCall=true, modal=%v single=%v", h.m.modal, h.m.toolModal.singleCall)
	}
	if !strings.Contains(h.m.View(), "[single tool call]") {
		t.Fatalf("expected [single tool call] badge:\n%s", h.m.View())
	}
	// First g stages 1 call; second g is blocked with toast.
	h.sendKey(keyChar("g"))
	if len(h.m.stagedCalls[id]) != 1 {
		t.Fatalf("expected 1 staged call, got %d", len(h.m.stagedCalls[id]))
	}
	h.sendKey(keyChar("g"))
	if len(h.m.stagedCalls[id]) != 1 || !h.m.toastIsErr || !strings.Contains(h.m.toast, "parallel_tool_calls") {
		t.Fatalf("expected second g blocked: staged=%d toast=%q isErr=%v", len(h.m.stagedCalls[id]), h.m.toast, h.m.toastIsErr)
	}
	// Form Ctrl+A is also blocked when 1 call is already staged.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlG})
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlA})
	if len(h.m.stagedCalls[id]) != 1 || !strings.Contains(h.m.toast, "parallel_tool_calls") {
		t.Fatalf("expected Ctrl+A blocked: staged=%d toast=%q", len(h.m.stagedCalls[id]), h.m.toast)
	}
	// Form Ctrl+S is also blocked when 1 call is already staged.
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if len(h.m.stagedCalls[id]) != 1 || !strings.Contains(h.m.toast, "parallel_tool_calls") {
		t.Fatalf("expected Ctrl+S blocked: staged=%d toast=%q", len(h.m.stagedCalls[id]), h.m.toast)
	}
}

func TestHistoryFiltersClearAndDiscardAll(t *testing.T) {
	h := newTUIHarness(t)
	ch1 := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"p1"}]}`)
	ch2 := h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"p2"}]}`)
	h.drive(h.m.Init())

	// Queue D opens confirm modal and discards all pending requests.
	h.sendKey(keyChar("D"))
	if h.m.modal != modalConfirm {
		t.Fatalf("expected confirm modal on D, got %v", h.m.modal)
	}
	h.sendKey(keyChar("y"))
	if r := <-ch1; r == nil || r.StatusCode != 503 {
		t.Fatalf("expected 503 for p1, got %+v", r)
	} else {
		r.Body.Close()
	}
	if r := <-ch2; r == nil || r.StatusCode != 503 {
		t.Fatalf("expected 503 for p2, got %+v", r)
	} else {
		r.Body.Close()
	}
	if len(h.m.pending) != 0 {
		t.Fatalf("expected pending empty after D+y, got %d", len(h.m.pending))
	}

	// Switch to History: F cycles status filter ("" -> "answered" -> "streamed" -> "errored" -> "discarded").
	h.sendKey(keyChar("2"))
	h.sendKey(keyChar("F"))
	if h.m.historyStatus != "answered" || len(h.m.history) != 0 {
		t.Fatalf("expected answered filter with 0 items, status=%q len=%d", h.m.historyStatus, len(h.m.history))
	}
	if !strings.Contains(h.m.View(), "[status:answered]") {
		t.Fatalf("expected [status:answered] pill in History header:\n%s", h.m.View())
	}
	h.sendKey(keyChar("F")) // streamed
	h.sendKey(keyChar("F")) // errored
	h.sendKey(keyChar("F")) // discarded
	if h.m.historyStatus != "discarded" || len(h.m.history) != 2 {
		t.Fatalf("expected discarded filter with 2 items, status=%q len=%d", h.m.historyStatus, len(h.m.history))
	}

	// L increases historyLimit by 200.
	h.sendKey(keyChar("L"))
	if h.m.historyLimit != 400 {
		t.Fatalf("expected historyLimit=400, got %d", h.m.historyLimit)
	}

	// C opens confirm modal and clears finished history.
	h.sendKey(keyChar("C"))
	if h.m.modal != modalConfirm {
		t.Fatalf("expected confirm modal on C, got %v", h.m.modal)
	}
	h.sendKey(keyChar("y"))
	if len(h.m.history) != 0 {
		t.Fatalf("expected empty history after C+y, got %d", len(h.m.history))
	}
}
