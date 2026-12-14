package tui

import (
	"fmt"
	"strings"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/openai"
)

type errorModal struct {
	open      bool
	requestID string
	idx       int
	isStream  bool
}

type errorPreset struct {
	key   string
	label string
	apply func(m *Model, id, draft string) tea.Cmd
}

var errorPresets = []errorPreset{
	{
		key:   "1",
		label: "429 Rate Limit (Retry-After: 5s)",
		apply: func(m *Model, id, _ string) tea.Cmd {
			return m.injectErrorCmd(id, client.ErrorInput{
				Status:      429,
				Code:        "rate_limit_exceeded",
				Message:     "Rate limit exceeded (injected by operator).",
				RetryAfterS: 5,
			}, fmt.Sprintf("Injected 429 on %s", shortID(id)))
		},
	},
	{
		key:   "2",
		label: "500 Server Error",
		apply: func(m *Model, id, _ string) tea.Cmd {
			return m.injectErrorCmd(id, client.ErrorInput{
				Status:  500,
				Code:    "server_error",
				Message: "Internal server error (injected by operator).",
			}, fmt.Sprintf("Injected 500 on %s", shortID(id)))
		},
	},
	{
		key:   "3",
		label: "400 Bad Request",
		apply: func(m *Model, id, _ string) tea.Cmd {
			return m.injectErrorCmd(id, client.ErrorInput{
				Status:  400,
				Code:    "invalid_request_error",
				Message: "Invalid request (injected by operator).",
			}, fmt.Sprintf("Injected 400 on %s", shortID(id)))
		},
	},
	{
		key:   "4",
		label: "401 Unauthorized",
		apply: func(m *Model, id, _ string) tea.Cmd {
			return m.injectErrorCmd(id, client.ErrorInput{
				Status:  401,
				Code:    "invalid_api_key",
				Message: "Authentication error (injected by operator).",
			}, fmt.Sprintf("Injected 401 on %s", shortID(id)))
		},
	},
	{
		key:   "5",
		label: "finish_reason: length (truncated)",
		apply: func(m *Model, id, draft string) tea.Cmd {
			text := draft
			if strings.TrimSpace(text) == "" {
				text = "Partial output truncated due to token limit."
			}
			return m.sendAnswerInput(id, client.AnswerInput{
				Text:         text,
				FinishReason: openai.FinishLength,
			}, fmt.Sprintf("Sent length-truncated reply to %s", shortID(id)))
		},
	},
	{
		key:   "6",
		label: "content_filter (refusal)",
		apply: func(m *Model, id, draft string) tea.Cmd {
			refusal := draft
			if strings.TrimSpace(refusal) == "" {
				refusal = "I cannot assist with that request."
			}
			return m.sendAnswerInput(id, client.AnswerInput{
				Refusal:      refusal,
				FinishReason: openai.FinishContentFilter,
			}, fmt.Sprintf("Sent refusal to %s", shortID(id)))
		},
	},
	{
		key:   "7",
		label: "Slow stream (120ms/word)",
		apply: func(m *Model, id, draft string) tea.Cmd {
			text := draft
			if strings.TrimSpace(text) == "" {
				text = "Streaming slowly word by word from HumanGPT."
			}
			return m.sendAnswerInput(id, client.AnswerInput{
				Text:         text,
				ChunkDelayMS: 120,
			}, fmt.Sprintf("Sent slow stream to %s", shortID(id)))
		},
	},
	{
		key:   "8",
		label: "Drop connection mid-stream",
		apply: func(m *Model, id, _ string) tea.Cmd {
			return m.injectErrorCmd(id, client.ErrorInput{
				DropMidStream: true,
			}, fmt.Sprintf("Dropped connection on %s", shortID(id)))
		},
	},
}

func (m *Model) openErrorModal() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil {
		return nil
	}
	m.composing = false
	m.composer.Blur()
	m.errorModal = errorModal{
		open:      true,
		requestID: sel.ID,
		idx:       0,
		isStream:  sel.Stream,
	}
	return nil
}

func (m *Model) handleErrorModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		m.errorModal.open = false
		return m, nil
	case "j", "down":
		if m.errorModal.idx < len(errorPresets)-1 {
			m.errorModal.idx++
		}
		return m, nil
	case "k", "up":
		if m.errorModal.idx > 0 {
			m.errorModal.idx--
		}
		return m, nil
	case "enter":
		return m.applyErrorPreset(m.errorModal.idx)
	case "1", "2", "3", "4", "5", "6", "7", "8":
		idx := int(msg.String()[0] - '1')
		return m.applyErrorPreset(idx)
	}
	return m, nil
}

func (m *Model) applyErrorPreset(idx int) (tea.Model, tea.Cmd) {
	if idx < 0 || idx >= len(errorPresets) {
		return m, nil
	}
	id := m.errorModal.requestID
	draft := m.drafts[id]
	m.errorModal.open = false
	m.dropQueuedFor(id)
	return m, errorPresets[idx].apply(m, id, draft)
}

func (m *Model) renderErrorModal() string {
	lines := []string{
		m.theme.sectionTitle.Render("Inject Error or Edge Case"),
		m.theme.muted.Render("Target: " + shortID(m.errorModal.requestID)),
		"",
	}
	for i, p := range errorPresets {
		label := fmt.Sprintf("[%s] %s", p.key, p.label)
		if !m.errorModal.isStream && (p.key == "7" || p.key == "8") {
			label += " (non-stream)"
		}
		if i == m.errorModal.idx {
			lines = append(lines, m.theme.itemSelected.Width(48).Render(label))
		} else {
			lines = append(lines, m.theme.itemNormal.Width(48).Render(label))
		}
	}
	lines = append(lines, "", m.theme.muted.Render("1-8 or Enter inject · j/k move · Esc cancel"))
	return m.theme.modalBox.Render(strings.Join(lines, "\n"))
}
