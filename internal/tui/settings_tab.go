package tui

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/openai"
)

func nextStreamMode(cur string) string {
	switch cur {
	case openai.ModeWordChunk:
		return openai.ModeCharChunk
	case openai.ModeCharChunk:
		return openai.ModeOnce
	default:
		return openai.ModeWordChunk
	}
}

func nextDelayPreset(cur int) int {
	for _, v := range []int{0, 150, 300, 500, 1000} {
		if cur < v {
			return v
		}
	}
	return 0
}

func nextCharGracePreset(cur int) int {
	for _, v := range []int{0, 150, 250, 350, 500, 1000} {
		if cur < v {
			return v
		}
	}
	return 0
}

func (m *Model) cycleStreamMode() tea.Cmd {
	cur := m.settings.StreamMode
	sel := m.selectedItem()
	if m.activeTab == tabQueue && sel != nil && sel.Stream {
		cur = m.effectiveStreamMode(sel)
	}
	nextMode := nextStreamMode(cur)
	next := m.settings
	next.StreamMode = nextMode
	m.settings = next
	for _, it := range m.pending {
		m.modeOverrides[it.ID] = nextMode
		if nextMode != openai.ModeCharChunk {
			delete(m.charBufs, it.ID)
			m.charSeq[it.ID]++
		}
	}
	toast := fmt.Sprintf("Stream mode: %s", nextMode)
	if nextMode == openai.ModeCharChunk {
		toast = fmt.Sprintf("Stream mode: char-chunk (grace %dms · 4 then g to change)", next.CharGraceMS)
	}
	if m.activeTab == tabQueue && sel != nil && !sel.Stream {
		toast = fmt.Sprintf("Default stream mode: %s (current request is non-stream)", nextMode)
	}
	return m.saveSettingsWithToastCmd(next, toast)
}

func (m *Model) handleSettingsKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "m", " ", "enter":
		return m, m.cycleStreamMode()
	case "+", "=":
		next := m.settings
		next.ChunkDelayMS = min(10000, next.ChunkDelayMS+25)
		return m, m.saveSettingsCmd(next)
	case "-", "_":
		next := m.settings
		next.ChunkDelayMS = max(0, next.ChunkDelayMS-25)
		return m, m.saveSettingsCmd(next)
	case "D":
		next := m.settings
		next.ChunkDelayMS = nextDelayPreset(next.ChunkDelayMS)
		return m, m.saveSettingsCmd(next)
	case "g":
		next := m.settings
		next.CharGraceMS = nextCharGracePreset(next.CharGraceMS)
		return m, m.saveSettingsCmd(next)
	case "t":
		m.modal = modalTimeout
		m.timeoutInput.SetValue(strconv.Itoa(m.settings.RequestTimeoutS))
		m.timeoutInput.CursorEnd()
		m.timeoutInput.Focus()
		return m, textinput.Blink
	case "p":
		next := m.settings
		next.Theme = nextThemeName(next.Theme)
		m.theme = newThemeByName(next.Theme)
		return m, m.saveSettingsCmd(next)
	case "b":
		next := m.settings
		next.Bell = !next.Bell
		return m, m.saveSettingsCmd(next)
	case "u":
		next := m.settings
		next.RulesPaused = !next.RulesPaused
		return m, m.saveSettingsCmd(next)
	case "R":
		return m, m.reloadRulesCmd()
	case "c":
		m.modal = modalSnippet
		return m, nil
	case "a":
		m.modal = modalAPIKey
		m.apiKeyInput.SetValue(m.settings.APIKey)
		m.apiKeyInput.CursorEnd()
		m.apiKeyInput.Focus()
		return m, textinput.Blink
	case "v":
		m.showAPIKey = !m.showAPIKey
	case "Y":
		if strings.TrimSpace(m.settings.APIKey) == "" {
			return m, m.setToast("No API key configured", true)
		}
		if err := copyClipboard(m.settings.APIKey); err != nil {
			return m, m.setToast(err.Error(), true)
		}
		return m, m.setToast("Copied API key to clipboard", false)
	case "j", "down":
		if m.settingsIdx < len(m.models)-1 {
			m.settingsIdx++
		}
	case "k", "up":
		if m.settingsIdx > 0 {
			m.settingsIdx--
		}
	case "n":
		m.modal = modalModelEditor
		m.modelAdding = true
		m.modelFieldIdx = 0
		m.modelIDInput.SetValue("")
		m.modelDescInput.SetValue("")
		m.modelPriceInput.SetValue("")
		m.modelCtxInput.SetValue("128000")
		m.modelVision = true
		m.modelToolUse = true
		m.focusModelEditorField()
		return m, textinput.Blink
	case "e":
		if len(m.models) == 0 {
			return m, nil
		}
		entry := m.models[m.settingsIdx]
		m.modal = modalModelEditor
		m.modelAdding = false
		m.modelFieldIdx = 1
		m.modelIDInput.SetValue(entry.ID)
		m.modelDescInput.SetValue(entry.Description)
		price := strings.TrimSpace(string(entry.Pricing))
		if price == "null" {
			price = ""
		}
		m.modelPriceInput.SetValue(price)
		ctxLen := entry.MaxModelLen
		if ctxLen <= 0 {
			ctxLen = 128000
		}
		m.modelCtxInput.SetValue(strconv.Itoa(ctxLen))
		m.modelVision = entry.SupportsVision || (entry.Capabilities != nil && entry.Capabilities.Vision)
		m.modelToolUse = entry.Capabilities == nil || entry.Capabilities.ToolUse
		m.focusModelEditorField()
		return m, textinput.Blink
	case "d":
		if len(m.models) == 0 {
			return m, nil
		}
		id := m.models[m.settingsIdx].ID
		c, base := m.client, m.ctx
		m.openConfirm("Delete Model?", "Delete model metadata for "+id+"?", "d", func() tea.Cmd {
			return func() tea.Msg {
				ctx, cancel := opContext(base)
				defer cancel()
				err := c.DeleteModel(ctx, id)
				if err != nil {
					if apiErr, ok := err.(*client.Error); ok && apiErr.Status == 404 {
						err = fmt.Errorf("cannot delete %s (defined in models.json)", id)
					}
				}
				return modelSavedMsg{err: err}
			}
		})
	}
	return m, nil
}

func (m *Model) focusModelEditorField() {
	m.modelIDInput.Blur()
	m.modelDescInput.Blur()
	m.modelPriceInput.Blur()
	m.modelCtxInput.Blur()
	switch m.modelFieldIdx {
	case 0:
		m.modelIDInput.Focus()
	case 1:
		m.modelDescInput.Focus()
	case 2:
		m.modelPriceInput.Focus()
	case 3:
		m.modelCtxInput.Focus()
	}
}

func (m *Model) cycleModelEditorField(dir int) tea.Cmd {
	minIdx := 1
	if m.modelAdding {
		minIdx = 0
	}
	span := 6 - minIdx
	m.modelFieldIdx = minIdx + ((m.modelFieldIdx-minIdx+dir)%span+span)%span
	m.focusModelEditorField()
	if m.modelFieldIdx <= 3 {
		return textarea.Blink
	}
	return nil
}

func (m *Model) handleModelEditorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.closeModal(modalModelEditor)
		return m, nil
	case tea.KeyTab:
		return m, m.cycleModelEditorField(1)
	case tea.KeyShiftTab:
		return m, m.cycleModelEditorField(-1)
	case tea.KeySpace, tea.KeyLeft, tea.KeyRight:
		if m.modelFieldIdx == 4 {
			m.modelVision = !m.modelVision
			return m, nil
		}
		if m.modelFieldIdx == 5 {
			m.modelToolUse = !m.modelToolUse
			return m, nil
		}
	case tea.KeyCtrlS, tea.KeyEnter:
		if msg.Type == tea.KeyEnter && m.modelAdding && m.modelFieldIdx == 0 {
			m.modelFieldIdx = 1
			m.focusModelEditorField()
			return m, textinput.Blink
		}
		id := strings.TrimSpace(m.modelIDInput.Value())
		desc := strings.TrimSpace(m.modelDescInput.Value())
		if id == "" {
			return m, m.setToast("Model ID is required", true)
		}
		priceRaw := strings.TrimSpace(m.modelPriceInput.Value())
		var pricing []byte
		if priceRaw != "" {
			if !json.Valid([]byte(priceRaw)) {
				return m, m.setToast("Pricing must be valid JSON", true)
			}
			pricing = []byte(priceRaw)
		}
		ctxRaw := strings.TrimSpace(m.modelCtxInput.Value())
		ctxLen := 0
		if ctxRaw != "" {
			n, err := strconv.Atoi(ctxRaw)
			if err != nil || n < 0 {
				return m, m.setToast("Max context must be a non-negative integer", true)
			}
			ctxLen = n
		}
		vision := m.modelVision
		toolUse := m.modelToolUse
		c, base := m.client, m.ctx
		return m, func() tea.Msg {
			ctx, cancel := opContext(base)
			defer cancel()
			return modelSavedMsg{err: c.SaveModelWithOptions(ctx, id, client.ModelSaveInput{
				Description: desc,
				Pricing:     pricing,
				Vision:      &vision,
				ToolUse:     &toolUse,
				MaxModelLen: ctxLen,
			})}
		}
	}
	var cmd tea.Cmd
	switch m.modelFieldIdx {
	case 0:
		if m.modelAdding {
			m.modelIDInput, cmd = m.modelIDInput.Update(msg)
		}
	case 1:
		m.modelDescInput, cmd = m.modelDescInput.Update(msg)
	case 2:
		m.modelPriceInput, cmd = m.modelPriceInput.Update(msg)
	case 3:
		m.modelCtxInput, cmd = m.modelCtxInput.Update(msg)
	}
	return m, cmd
}

func (m *Model) handleAPIKeyEditorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.closeModal(modalAPIKey)
		m.apiKeyInput.Blur()
		return m, nil
	case tea.KeyCtrlG:
		m.apiKeyInput.SetValue("sk-humangpt-" + openai.RandomHex(12))
		m.apiKeyInput.CursorEnd()
		return m, nil
	case tea.KeyEnter, tea.KeyCtrlS:
		m.closeModal(modalAPIKey)
		m.apiKeyInput.Blur()
		next := m.settings
		next.APIKey = strings.TrimSpace(m.apiKeyInput.Value())
		return m, m.saveSettingsCmd(next)
	}
	var cmd tea.Cmd
	m.apiKeyInput, cmd = m.apiKeyInput.Update(msg)
	return m, cmd
}

func (m *Model) handleTimeoutEditorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.closeModal(modalTimeout)
		m.timeoutInput.Blur()
		return m, nil
	case tea.KeyEnter, tea.KeyCtrlS:
		val, err := strconv.Atoi(strings.TrimSpace(m.timeoutInput.Value()))
		if err != nil || val < 0 || val > 86400 {
			return m, m.setToast("Timeout must be between 0 and 86400 seconds", true)
		}
		m.closeModal(modalTimeout)
		m.timeoutInput.Blur()
		next := m.settings
		next.RequestTimeoutS = val
		return m, m.saveSettingsCmd(next)
	}
	var cmd tea.Cmd
	m.timeoutInput, cmd = m.timeoutInput.Update(msg)
	return m, cmd
}

func (m *Model) handleSnippetModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q", "enter":
		m.closeModal(modalSnippet)
	case "1", "y":
		py, _ := m.buildQuickSnippets()
		if err := copyClipboard(py); err != nil {
			return m, m.setToast(err.Error(), true)
		}
		m.closeModal(modalSnippet)
		return m, m.setToast("Copied Python SDK snippet", false)
	case "2":
		_, curlCmd := m.buildQuickSnippets()
		if err := copyClipboard(curlCmd); err != nil {
			return m, m.setToast(err.Error(), true)
		}
		m.closeModal(modalSnippet)
		return m, m.setToast("Copied curl command", false)
	}
	return m, nil
}

func (m *Model) openExportModal() tea.Cmd {
	if m.detail == nil {
		return m.setToast("Loading request...", false)
	}
	if len(m.detail.Answer) == 0 || string(m.detail.Answer) == "null" {
		return m.setToast("Only answered requests can be exported", true)
	}
	m.modal = modalExport
	return nil
}

func (m *Model) exportRulePath() string {
	if m.meta != nil && strings.TrimSpace(m.meta.RulesFile) != "" {
		return m.meta.RulesFile
	}
	return "humangpt-rules.yaml"
}

func (m *Model) exportFixtureDir() string {
	if m.meta != nil && strings.TrimSpace(m.meta.RecordDir) != "" {
		return m.meta.RecordDir
	}
	return "fixtures"
}

func (m *Model) handleExportModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		m.closeModal(modalExport)
	case "1", "y":
		yamlText, err := BuildYAMLRuleFromDetail(m.detail)
		if err != nil {
			m.closeModal(modalExport)
			return m, m.setToast(err.Error(), true)
		}
		m.closeModal(modalExport)
		if err := copyClipboard(yamlText); err != nil {
			return m, m.setToast(err.Error(), true)
		}
		return m, m.setToast("Copied YAML rule to clipboard", false)
	case "2":
		if m.detail == nil {
			m.closeModal(modalExport)
			return m, m.setToast("No request selected", true)
		}
		id := m.detail.Request.ID
		target := m.exportRulePath()
		m.closeModal(modalExport)
		c, base := m.client, m.ctx
		return m, func() tea.Msg {
			ctx, cancel := opContext(base)
			defer cancel()
			res, err := c.ExportRule(ctx, id, target)
			if err != nil {
				return actionDoneMsg{err: err}
			}
			msg := "Saved rule to " + res.Path
			if res.Reloaded {
				msg += " (reloaded)"
			}
			return actionDoneMsg{toast: msg, refresh: res.Reloaded}
		}
	case "3":
		if m.detail == nil {
			m.closeModal(modalExport)
			return m, m.setToast("No request selected", true)
		}
		id := m.detail.Request.ID
		dir := m.exportFixtureDir()
		m.closeModal(modalExport)
		c, base := m.client, m.ctx
		return m, func() tea.Msg {
			ctx, cancel := opContext(base)
			defer cancel()
			savedDir, err := c.ExportFixture(ctx, id, dir)
			if err != nil {
				return actionDoneMsg{err: err}
			}
			return actionDoneMsg{toast: "Saved replay fixture to " + savedDir}
		}
	}
	return m, nil
}
