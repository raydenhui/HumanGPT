package tui

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/openai"
)

const (
	errorStepPresets = iota
	errorStepCustom
)

type errorModal struct {
	open      bool
	step      int
	requestID string
	idx       int
	isStream  bool
	customIn  [4]textinput.Model
	customIdx int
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

func newCustomErrorInputs() [4]textinput.Model {
	specs := []struct {
		prompt, ph, val string
	}{
		{"Status:      ", "400-599 (empty = stream delay only)", "503"},
		{"Code:        ", "e.g. rate_limit_exceeded", ""},
		{"Message:     ", "Error message", "Service unavailable (injected)"},
		{"Retry/Delay: ", "Retry-After (s) or chunk delay (ms)", "0"},
	}
	var out [4]textinput.Model
	for i, s := range specs {
		in := textinput.New()
		in.Prompt = s.prompt
		in.Placeholder = s.ph
		in.Width = 38
		in.SetValue(s.val)
		out[i] = in
	}
	return out
}

func (m *Model) syncErrorModalWidths() {
	modalW := min(64, max(44, m.width-8))
	inW := max(16, modalW-4-13)
	for i := range m.errorModal.customIn {
		m.errorModal.customIn[i].Width = inW
	}
}

func (m *Model) openErrorModal() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil {
		return nil
	}
	m.clearSelection()
	m.composing = false
	m.composer.Blur()
	m.errorModal = errorModal{
		open:      true,
		step:      errorStepPresets,
		requestID: sel.ID,
		idx:       0,
		isStream:  sel.Stream,
		customIn:  newCustomErrorInputs(),
	}
	m.syncErrorModalWidths()
	return nil
}

func (m *Model) enterCustomErrorForm() tea.Cmd {
	m.errorModal.step = errorStepCustom
	m.errorModal.customIdx = 0
	for i := range m.errorModal.customIn {
		m.errorModal.customIn[i].Blur()
	}
	m.errorModal.customIn[0].Focus()
	return textinput.Blink
}

func (m *Model) handleErrorModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.errorModal.step == errorStepCustom {
		return m.handleCustomErrorKey(msg)
	}
	maxIdx := len(errorPresets) // extra item at end: "[9] Custom error / chunk delay..."
	switch msg.String() {
	case "esc", "q":
		m.errorModal.open = false
		return m, nil
	case "j", "down":
		if m.errorModal.idx < maxIdx {
			m.errorModal.idx++
		}
		return m, nil
	case "k", "up":
		if m.errorModal.idx > 0 {
			m.errorModal.idx--
		}
		return m, nil
	case "enter":
		if m.errorModal.idx == len(errorPresets) {
			return m, m.enterCustomErrorForm()
		}
		return m.applyErrorPreset(m.errorModal.idx)
	case "9":
		return m, m.enterCustomErrorForm()
	case "1", "2", "3", "4", "5", "6", "7", "8":
		idx := int(msg.String()[0] - '1')
		return m.applyErrorPreset(idx)
	}
	return m, nil
}

func (m *Model) handleCustomErrorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.errorModal.step = errorStepPresets
		return m, nil
	case tea.KeyTab, tea.KeyDown:
		m.errorModal.customIn[m.errorModal.customIdx].Blur()
		m.errorModal.customIdx = (m.errorModal.customIdx + 1) % 4
		m.errorModal.customIn[m.errorModal.customIdx].Focus()
		return m, textinput.Blink
	case tea.KeyShiftTab, tea.KeyUp:
		m.errorModal.customIn[m.errorModal.customIdx].Blur()
		m.errorModal.customIdx = (m.errorModal.customIdx + 3) % 4
		m.errorModal.customIn[m.errorModal.customIdx].Focus()
		return m, textinput.Blink
	case tea.KeyEnter, tea.KeyCtrlS:
		return m.submitCustomError()
	}
	var cmd tea.Cmd
	idx := m.errorModal.customIdx
	m.errorModal.customIn[idx], cmd = m.errorModal.customIn[idx].Update(msg)
	return m, cmd
}

func (m *Model) submitCustomError() (tea.Model, tea.Cmd) {
	id := m.errorModal.requestID
	statusStr := strings.TrimSpace(m.errorModal.customIn[0].Value())
	code := strings.TrimSpace(m.errorModal.customIn[1].Value())
	msgText := strings.TrimSpace(m.errorModal.customIn[2].Value())
	numStr := strings.TrimSpace(m.errorModal.customIn[3].Value())

	numVal := 0
	if numStr != "" {
		v, err := strconv.Atoi(numStr)
		if err != nil || v < 0 {
			return m, m.setToast("Retry/Delay must be a non-negative integer", true)
		}
		numVal = v
	}

	if statusStr == "" {
		if numVal <= 0 {
			return m, m.setToast("Set HTTP Status (400-599) or Delay > 0 ms", true)
		}
		text := m.drafts[id]
		if strings.TrimSpace(text) == "" {
			text = "Delayed stream reply from HumanGPT."
		}
		m.errorModal.open = false
		m.dropQueuedFor(id)
		return m, m.sendAnswerInput(id, client.AnswerInput{
			Text:         text,
			ChunkDelayMS: numVal,
		}, fmt.Sprintf("Sent %dms stream delay to %s", numVal, shortID(id)))
	}

	status, err := strconv.Atoi(statusStr)
	if err != nil || status < 400 || status > 599 {
		return m, m.setToast("HTTP status must be between 400 and 599", true)
	}
	m.errorModal.open = false
	m.dropQueuedFor(id)
	return m, m.injectErrorCmd(id, client.ErrorInput{
		Status:      status,
		Code:        code,
		Message:     msgText,
		RetryAfterS: numVal,
	}, fmt.Sprintf("Injected %d on %s", status, shortID(id)))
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
	if m.errorModal.step == errorStepCustom {
		lines := []string{
			m.theme.sectionTitle.Render("Custom Error or Stream Delay"),
			m.theme.muted.Render("Target: " + shortID(m.errorModal.requestID)),
			"",
		}
		for i := range m.errorModal.customIn {
			lines = append(lines, m.mark(fmt.Sprintf("err:field:%d", i), m.errorModal.customIn[i].View()))
		}
		lines = append(lines, "", m.theme.muted.Render("Tab field · Enter / Ctrl+S send · Esc back"))
		return m.theme.modalBox.Width(min(64, max(44, m.width-8))).Render(strings.Join(lines, "\n"))
	}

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
		var row string
		if i == m.errorModal.idx {
			row = m.theme.itemSelected.Width(48).Render(label)
		} else {
			row = m.theme.itemNormal.Width(48).Render(label)
		}
		lines = append(lines, m.mark(fmt.Sprintf("err:preset:%d", i), row))
	}
	customLabel := "[9] Custom status / delay..."
	var customRow string
	if m.errorModal.idx == len(errorPresets) {
		customRow = m.theme.itemSelected.Width(48).Render(customLabel)
	} else {
		customRow = m.theme.itemNormal.Width(48).Render(customLabel)
	}
	lines = append(lines, m.mark("err:custom", customRow))
	lines = append(lines, "", m.theme.muted.Render("1-9 or Enter · j/k move · Esc cancel"))
	return m.theme.modalBox.Render(strings.Join(lines, "\n"))
}
