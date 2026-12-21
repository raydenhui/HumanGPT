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
