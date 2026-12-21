package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/raydenhui/HumanGPT/internal/store"
)

func (m *Model) clearSelection() {
	if m.selection.target == selNone && !m.selection.dragging {
		return
	}
	prev := m.selection.target
	m.selection.clear()
	switch prev {
	case selDetail:
		m.renderDetailViewportContent()
	case selToolDesc:
		m.renderToolDescViewportContent()
	}
}

func (m *Model) copySelectionCmd() tea.Cmd {
	if !m.selection.active() {
		return nil
	}
	base := m.detailBaseContent
	if m.selection.target == selToolDesc {
		base = m.toolDescBaseContent
	}
	start, end := m.selection.bounds()
	text := extractSelectedText(base, start, end)
	m.clearSelection()
	if text == "" {
		return nil
	}
	if err := copyClipboard(text); err != nil {
		return m.setToast(err.Error(), true)
	}
	return m.setToast(fmt.Sprintf("Copied %d chars to clipboard", utf8.RuneCountInString(text)), false)
}

func (m *Model) isDoubleClick(zone string) bool {
	now := m.now()
	double := m.lastClickZone == zone && !m.lastClickAt.IsZero() && now.Sub(m.lastClickAt) <= 450*time.Millisecond
	if double {
		m.lastClickZone = ""
		m.lastClickAt = time.Time{}
	} else {
		m.lastClickZone = zone
		m.lastClickAt = now
	}
	return double
}

func (m *Model) viewportTextPos(target selTarget, px, py int) (textPos, bool) {
	var zoneKey string
	var yOff, width, height, totalLines int
	switch target {
	case selDetail:
		zoneKey = "detail:vp"
		yOff = m.viewport.YOffset
		width = m.viewport.Width
		height = m.viewport.Height
		totalLines = m.viewport.TotalLineCount()
	case selToolDesc:
		zoneKey = "tool:desc"
		yOff = m.toolModal.descVP.YOffset
		width = m.toolModal.descVP.Width
		height = m.toolModal.descVP.Height
		totalLines = m.toolModal.descVP.TotalLineCount()
	default:
		return textPos{}, false
	}
	r, ok := m.zones.rectOf(zoneKey)
	if !ok {
		return textPos{}, false
	}
	relY := py - r.y
	if relY < 0 {
		relY = 0
	} else if relY >= height {
		relY = max(0, height-1)
	}
	line := yOff + relY
	if totalLines > 0 {
		line = min(totalLines-1, max(0, line))
	} else {
		line = 0
	}
	col := max(0, min(width, px-r.x))
	return textPos{line: line, col: col}, true
}

func (m *Model) handleMouse(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	// Wheel events.
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		return m.handleMouseWheel(msg.X, msg.Y, -1)
	case tea.MouseButtonWheelDown:
		return m.handleMouseWheel(msg.X, msg.Y, 1)
	}

	// Active drag selection motion / release.
	if m.selection.dragging {
		switch msg.Action {
		case tea.MouseActionMotion:
			var r rect
			var ok bool
			switch m.selection.target {
			case selDetail:
				if r, ok = m.zones.rectOf("detail:vp"); ok {
					if msg.Y < r.y {
						m.viewport.LineUp(1)
					} else if msg.Y >= r.y+r.h {
						m.viewport.LineDown(1)
					}
				}
			case selToolDesc:
				if r, ok = m.zones.rectOf("tool:desc"); ok {
					if msg.Y < r.y {
						m.toolModal.descVP.LineUp(1)
					} else if msg.Y >= r.y+r.h {
						m.toolModal.descVP.LineDown(1)
					}
				}
			}
			if pos, ok := m.viewportTextPos(m.selection.target, msg.X, msg.Y); ok {
				m.selection.focus = pos
				switch m.selection.target {
				case selDetail:
					m.renderDetailViewportContent()
				case selToolDesc:
					m.renderToolDescViewportContent()
				}
			}
			return m, nil
		case tea.MouseActionRelease:
			m.selection.dragging = false
			if !m.selection.active() {
				m.clearSelection()
			}
			return m, nil
		}
	}

	// Right-click copies active text selection.
	if msg.Button == tea.MouseButtonRight && msg.Action == tea.MouseActionPress {
		if m.selection.active() {
			return m, m.copySelectionCmd()
		}
		return m, nil
	}

	if msg.Button != tea.MouseButtonLeft || msg.Action != tea.MouseActionPress {
		return m, nil
	}

	// Footer buttons are always clickable.
	if fk := m.zones.hit(msg.X, msg.Y, "footer:"); fk != "" {
		action := strings.TrimPrefix(fk, "footer:")
		return m.handleFooterClick(action)
	}

	if m.hasModalOpen() {
		return m.handleModalMousePress(msg.X, msg.Y)
	}

	// Header tabs.
	if tk := m.zones.hit(msg.X, msg.Y, "tab:"); tk != "" {
		if idx, err := strconv.Atoi(strings.TrimPrefix(tk, "tab:")); err == nil {
			return m, m.switchTab(idx)
		}
	}

	switch m.activeTab {
	case tabQueue, tabHistory:
		return m.handleRequestsMousePress(msg.X, msg.Y)
	case tabTemplates:
		if k := m.zones.hit(msg.X, msg.Y, "tpl:"); k != "" {
			m.clearSelection()
			if idx, err := strconv.Atoi(strings.TrimPrefix(k, "tpl:")); err == nil && idx >= 0 && idx < len(m.templates) {
				m.tplIdx = idx
				if m.isDoubleClick(k) {
					return m.handleTemplatesKey(runeKey('e'))
				}
			}
			return m, nil
		}
	case tabSettings:
		return m.handleSettingsMousePress(msg.X, msg.Y)
	}

	m.clearSelection()
	return m, nil
}

func (m *Model) handleMouseWheel(px, py, dir int) (tea.Model, tea.Cmd) {
	if m.modal == modalTool {
		if m.zones.inRect("tool:list", px, py) && m.toolModal.step == toolStepPicker {
			next := clampIdx(m.toolModal.pickerIdx+dir, len(m.toolModal.tools))
			if next != m.toolModal.pickerIdx {
				m.toolModal.pickerIdx = next
				m.syncToolDescViewport(true)
			}
			return m, nil
		}
		if dir < 0 {
			m.toolModal.descVP.LineUp(3)
		} else {
			m.toolModal.descVP.LineDown(3)
		}
		return m, nil
	}
	if m.hasModalOpen() {
		return m, nil
	}
	switch m.activeTab {
	case tabQueue:
		if m.zones.inRect("list:pane", px, py) && len(m.pending) > 0 {
			next := clampIdx(m.pendingIdx+dir, len(m.pending))
			if next != m.pendingIdx {
				m.pendingIdx = next
				return m, m.ensureSelectedDetail()
			}
			return m, nil
		}
		if dir < 0 {
			m.viewport.LineUp(3)
		} else {
			m.viewport.LineDown(3)
		}
	case tabHistory:
		if m.zones.inRect("list:pane", px, py) && len(m.history) > 0 {
			next := clampIdx(m.historyIdx+dir, len(m.history))
			if next != m.historyIdx {
				m.historyIdx = next
				return m, m.ensureSelectedDetail()
			}
			return m, nil
		}
		if dir < 0 {
			m.viewport.LineUp(3)
		} else {
			m.viewport.LineDown(3)
		}
	case tabTemplates:
		if len(m.templates) > 0 {
			m.tplIdx = clampIdx(m.tplIdx+dir, len(m.templates))
		}
	case tabSettings:
		if len(m.models) > 0 {
			m.settingsIdx = clampIdx(m.settingsIdx+dir, len(m.models))
		}
	}
	return m, nil
}

func (m *Model) handleRequestsMousePress(px, py int) (tea.Model, tea.Cmd) {
	if m.zones.inRect("detail:vp", px, py) {
		if m.composing {
			if sel := m.selectedItem(); sel != nil {
				m.drafts[sel.ID] = m.composer.Value()
			}
			m.composing = false
			m.composer.Blur()
		}
		m.detailFocus = true
		m.clearSelection()
		if pos, ok := m.viewportTextPos(selDetail, px, py); ok {
			m.selection = textSelection{
				target:   selDetail,
				dragging: true,
				anchor:   pos,
				focus:    pos,
			}
		}
		return m, nil
	}

	m.clearSelection()

	if m.zones.inRect("detail:suggestion", px, py) && m.activeTab == tabQueue {
		return m, m.acceptSuggestion()
	}
	if m.zones.inRect("detail:staged", px, py) && m.activeTab == tabQueue {
		return m, m.openToolModal()
	}
	if m.zones.inRect("detail:reasoning", px, py) && m.activeTab == tabQueue {
		return m, m.openReasoningModal()
	}
	if m.zones.inRect("detail:composer", px, py) && m.activeTab == tabQueue {
		sel := m.selectedItem()
		if sel != nil && sel.State == store.StatePending {
			m.detailFocus = false
			m.composing = true
			m.composer.Focus()
			m.syncComposerToSelected()
			return m, tea.Batch(m.claimCmd(sel.ID), textarea.Blink)
		}
		return m, nil
	}

	if lk := m.zones.hit(px, py, "list:"); lk != "" && lk != "list:pane" {
		idx, err := strconv.Atoi(strings.TrimPrefix(lk, "list:"))
		if err != nil {
			return m, nil
		}
		m.detailFocus = false
		if m.composing {
			if sel := m.selectedItem(); sel != nil {
				m.drafts[sel.ID] = m.composer.Value()
			}
			m.composing = false
			m.composer.Blur()
		}
		if m.activeTab == tabQueue && idx >= 0 && idx < len(m.pending) {
			m.pendingIdx = idx
			cmd := m.ensureSelectedDetail()
			if m.isDoubleClick(lk) {
				sel := m.selectedItem()
				if sel != nil && sel.State == store.StatePending {
					m.composing = true
					m.composer.Focus()
					m.syncComposerToSelected()
					return m, tea.Batch(cmd, m.claimCmd(sel.ID), textarea.Blink)
				}
			}
			return m, cmd
		}
		if m.activeTab == tabHistory && idx >= 0 && idx < len(m.history) {
			m.historyIdx = idx
			return m, m.ensureSelectedDetail()
		}
	}
	return m, nil
}

func (m *Model) handleSettingsMousePress(px, py int) (tea.Model, tea.Cmd) {
	m.clearSelection()
	hit := m.zones.hit(px, py, "set:", "model:")
	switch hit {
	case "set:mode":
		return m, m.cycleStreamMode()
	case "set:delay":
		return m.handleSettingsKey(runeKey('D'))
	case "set:grace":
		return m.handleSettingsKey(runeKey('g'))
	case "set:timeout":
		return m.handleSettingsKey(runeKey('t'))
	case "set:theme":
		return m.handleSettingsKey(runeKey('p'))
	case "set:bell":
		return m.handleSettingsKey(runeKey('b'))
	case "set:apikey":
		return m.handleSettingsKey(runeKey('a'))
	case "set:key-vis":
		return m.handleSettingsKey(runeKey('v'))
	case "set:key-copy":
		return m.handleSettingsKey(runeKey('Y'))
	case "set:snippet":
		return m.handleSettingsKey(runeKey('c'))
	case "set:rules":
		return m.handleSettingsKey(runeKey('u'))
	}
	if strings.HasPrefix(hit, "model:") {
		if idx, err := strconv.Atoi(strings.TrimPrefix(hit, "model:")); err == nil && idx >= 0 && idx < len(m.models) {
			m.settingsIdx = idx
			if m.isDoubleClick(hit) {
				return m.handleSettingsKey(runeKey('e'))
			}
		}
	}
	return m, nil
}

func (m *Model) handleModalMousePress(px, py int) (tea.Model, tea.Cmd) {
	// Clicking outside the modal box acts like Esc (clearing selection first).
	if !m.zones.inRect("modal:box", px, py) {
		m.clearSelection()
		return m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	}

	if m.modal == modalTool {
		if m.zones.inRect("tool:desc", px, py) {
			m.clearSelection()
			m.toolModal.descFocus = true
			if pos, ok := m.viewportTextPos(selToolDesc, px, py); ok {
				m.selection = textSelection{
					target:   selToolDesc,
					dragging: true,
					anchor:   pos,
					focus:    pos,
				}
			}
			return m, nil
		}
		m.clearSelection()
		if m.toolModal.step == toolStepPicker {
			if k := m.zones.hit(px, py, "tool:item:"); k != "" {
				if idx, err := strconv.Atoi(strings.TrimPrefix(k, "tool:item:")); err == nil && idx >= 0 && idx < len(m.toolModal.tools) {
					m.toolModal.descFocus = false
					if m.toolModal.pickerIdx != idx {
						m.toolModal.pickerIdx = idx
						m.syncToolDescViewport(true)
					}
					if m.isDoubleClick(k) {
						return m, m.enterToolForm()
					}
				}
			}
			return m, nil
		}
		if k := m.zones.hit(px, py, "tool:field:"); k != "" && !m.toolModal.rawMode {
			if idx, err := strconv.Atoi(strings.TrimPrefix(k, "tool:field:")); err == nil && idx >= 0 && idx < len(m.toolModal.fieldInputs) {
				if idx != m.toolModal.fieldIdx {
					return m, m.focusToolField(idx)
				}
				m.toolModal.fieldInputs[idx].Focus()
				return m, textarea.Blink
			}
		}
		if m.zones.inRect("tool:raw", px, py) && m.toolModal.rawMode {
			m.toolModal.rawInput.Focus()
			return m, textarea.Blink
		}
		return m, nil
	}

	m.clearSelection()

	if m.modal == modalError {
		if m.errorModal.step == errorStepPresets {
			if m.zones.inRect("err:custom", px, py) {
				return m, m.enterCustomErrorForm()
			}
			if k := m.zones.hit(px, py, "err:preset:"); k != "" {
				if idx, err := strconv.Atoi(strings.TrimPrefix(k, "err:preset:")); err == nil {
					m.errorModal.idx = idx
					return m.applyErrorPreset(idx)
				}
			}
			return m, nil
		}
		if k := m.zones.hit(px, py, "err:field:"); k != "" {
			if idx, err := strconv.Atoi(strings.TrimPrefix(k, "err:field:")); err == nil && idx >= 0 && idx < len(m.errorModal.customIn) {
				m.errorModal.customIn[m.errorModal.customIdx].Blur()
				m.errorModal.customIdx = idx
				m.errorModal.customIn[idx].Focus()
				return m, textinput.Blink
			}
		}
		return m, nil
	}

	if m.modal == modalTplPicker {
		if k := m.zones.hit(px, py, "tplpick:"); k != "" {
			if idx, err := strconv.Atoi(strings.TrimPrefix(k, "tplpick:")); err == nil && idx >= 0 && idx < len(m.templates) {
				m.tplPickIdx = idx
				return m.handleTemplatePickerKey(tea.KeyMsg{Type: tea.KeyEnter})
			}
		}
		return m, nil
	}

	if m.modal == modalTplEditor {
		if m.zones.inRect("tpledit:name", px, py) {
			m.tplFocusBody = false
			m.tplBodyInput.Blur()
			m.tplNameInput.Focus()
			return m, textinput.Blink
		}
		if m.zones.inRect("tpledit:body", px, py) {
			m.tplFocusBody = true
			m.tplNameInput.Blur()
			m.tplBodyInput.Focus()
			return m, textarea.Blink
		}
		return m, nil
	}

	if m.modal == modalModelEditor {
		switch {
		case m.zones.inRect("modedit:id", px, py) && m.modelAdding:
			m.modelFieldIdx = 0
			m.focusModelEditorField()
			return m, textinput.Blink
		case m.zones.inRect("modedit:desc", px, py):
			m.modelFieldIdx = 1
			m.focusModelEditorField()
			return m, textinput.Blink
		case m.zones.inRect("modedit:price", px, py):
			m.modelFieldIdx = 2
			m.focusModelEditorField()
			return m, textinput.Blink
		case m.zones.inRect("modedit:ctx", px, py):
			m.modelFieldIdx = 3
			m.focusModelEditorField()
			return m, textinput.Blink
		case m.zones.inRect("modedit:vision", px, py):
			m.modelFieldIdx = 4
			m.modelVision = !m.modelVision
			m.focusModelEditorField()
			return m, nil
		case m.zones.inRect("modedit:tools", px, py):
			m.modelFieldIdx = 5
			m.modelToolUse = !m.modelToolUse
			m.focusModelEditorField()
			return m, nil
		}
		return m, nil
	}

	if m.modal == modalSnippet {
		if m.zones.inRect("snippet:py", px, py) {
			return m.handleSnippetModalKey(runeKey('1'))
		}
		if m.zones.inRect("snippet:curl", px, py) {
			return m.handleSnippetModalKey(runeKey('2'))
		}
		return m, nil
	}

	if m.modal == modalExport {
		switch m.zones.hit(px, py, "export:") {
		case "export:1":
			return m.handleExportModalKey(runeKey('1'))
		case "export:2":
			return m.handleExportModalKey(runeKey('2'))
		case "export:3":
			return m.handleExportModalKey(runeKey('3'))
		}
		return m, nil
	}

	if m.modal == modalImageViewer {
		switch m.zones.hit(px, py, "img:") {
		case "img:prev":
			return m.handleImageViewerKey(tea.KeyMsg{Type: tea.KeyLeft})
		case "img:next":
			return m.handleImageViewerKey(tea.KeyMsg{Type: tea.KeyRight})
		case "img:open":
			return m.handleImageViewerKey(runeKey('o'))
		case "img:close":
			return m.handleImageViewerKey(tea.KeyMsg{Type: tea.KeyEsc})
		}
		return m, nil
	}

	if m.modal == modalConfirm {
		switch m.zones.hit(px, py, "confirm:") {
		case "confirm:yes":
			return m.handleConfirmModalKey(tea.KeyMsg{Type: tea.KeyEnter})
		case "confirm:no":
			return m.handleConfirmModalKey(tea.KeyMsg{Type: tea.KeyEsc})
		}
		return m, nil
	}

	return m, nil
}

func (m *Model) handleFooterClick(action string) (tea.Model, tea.Cmd) {
	switch action {
	case "copy-sel":
		return m, m.copySelectionCmd()
	case "clear-sel":
		m.clearSelection()
		return m, nil
	case "confirm-yes":
		if m.modal == modalConfirm {
			return m.handleConfirmModalKey(tea.KeyMsg{Type: tea.KeyEnter})
		}
	case "confirm-no":
		if m.modal == modalConfirm {
			return m.handleConfirmModalKey(tea.KeyMsg{Type: tea.KeyEsc})
		}
	case "esc":
		m.clearSelection()
		return m.handleKey(tea.KeyMsg{Type: tea.KeyEsc})
	case "enter":
		return m.handleKey(tea.KeyMsg{Type: tea.KeyEnter})
	case "send":
		switch {
		case m.modal == modalTool && m.toolModal.step == toolStepForm:
			return m.stageAndSubmitToolForm()
		case m.modal == modalTool && m.toolModal.step == toolStepPicker:
			return m.handleToolPickerKey(tea.KeyMsg{Type: tea.KeyCtrlS})
		case m.modal == modalError && m.errorModal.step == errorStepCustom:
			return m.submitCustomError()
		case m.modal == modalTplEditor:
			return m.handleTemplateEditorKey(tea.KeyMsg{Type: tea.KeyCtrlS})
		case m.modal == modalModelEditor:
			return m.handleModelEditorKey(tea.KeyMsg{Type: tea.KeyCtrlS})
		case m.modal == modalAPIKey:
			return m.handleAPIKeyEditorKey(tea.KeyMsg{Type: tea.KeyEnter})
		case m.modal == modalTimeout:
			return m.handleTimeoutEditorKey(tea.KeyMsg{Type: tea.KeyEnter})
		case m.modal == modalReasoning:
			return m.handleReasoningModalKey(tea.KeyMsg{Type: tea.KeyCtrlS})
		case m.composing:
			return m, m.submitComposer()
		}
	case "next-field":
		switch {
		case m.modal == modalTool && m.toolModal.step == toolStepForm && !m.toolModal.rawMode:
			return m, m.focusToolField(m.toolModal.fieldIdx + 1)
		case m.modal == modalError && m.errorModal.step == errorStepCustom:
			return m.handleCustomErrorKey(tea.KeyMsg{Type: tea.KeyTab})
		case m.modal == modalTplEditor:
			return m.handleTemplateEditorKey(tea.KeyMsg{Type: tea.KeyTab})
		case m.modal == modalModelEditor:
			return m.handleModelEditorKey(tea.KeyMsg{Type: tea.KeyTab})
		}
	case "gen":
		switch {
		case m.modal == modalTool && m.toolModal.step == toolStepPicker:
			return m.handleToolPickerKey(runeKey('g'))
		case m.modal == modalTool && m.toolModal.step == toolStepForm:
			if err := m.applyGeneratedToToolForm(); err != nil {
				return m, m.setToast(err.Error(), true)
			}
			return m, nil
		case m.modal == modalAPIKey:
			return m.handleAPIKeyEditorKey(tea.KeyMsg{Type: tea.KeyCtrlG})
		case m.composing:
			return m, m.generateResponseSkeleton()
		}
	case "raw":
		if m.modal == modalTool && m.toolModal.step == toolStepForm {
			m.toggleToolRawMode()
			m.syncToolDescViewport(false)
			return m, nil
		}
		if m.activeTab == tabHistory {
			m.clearSelection()
			m.showRaw = !m.showRaw
			m.refreshViewport()
			return m, nil
		}
	case "editor":
		if m.modal == modalTool && m.toolModal.step == toolStepForm {
			return m, m.openExternalEditor()
		}
		if m.composing {
			return m, m.openComposerExternalEditor()
		}
	case "add":
		if m.modal == modalTool && m.toolModal.step == toolStepForm {
			return m.handleToolFormKey(tea.KeyMsg{Type: tea.KeyCtrlA})
		}
	case "undo":
		if m.modal == modalTool && m.toolModal.step == toolStepPicker {
			return m.handleToolPickerKey(runeKey('x'))
		}
	case "pgdn":
		if m.modal == modalTool {
			m.toolModal.descVP.HalfViewDown()
		} else {
			m.viewport.HalfViewDown()
		}
		return m, nil
	case "top":
		if m.modal == modalTool {
			m.toolModal.descVP.GotoTop()
		} else {
			m.viewport.GotoTop()
		}
		return m, nil
	case "scroll-down":
		if m.modal == modalTool {
			m.toolModal.descVP.LineDown(1)
		} else {
			m.viewport.LineDown(1)
		}
		return m, nil
	case "tab":
		if m.modal == modalTool && m.toolModal.step == toolStepPicker {
			m.toolModal.descFocus = !m.toolModal.descFocus
			return m, nil
		}
		m.detailFocus = !m.detailFocus
		return m, nil
	case "down":
		switch {
		case m.modal == modalError && m.errorModal.step == errorStepPresets:
			if m.errorModal.idx < len(errorPresets) {
				m.errorModal.idx++
			} else {
				m.errorModal.idx = 0
			}
		case m.modal == modalTool && m.toolModal.step == toolStepPicker && len(m.toolModal.tools) > 0:
			m.toolModal.pickerIdx = (m.toolModal.pickerIdx + 1) % len(m.toolModal.tools)
			m.syncToolDescViewport(true)
		case m.modal == modalTplPicker && len(m.templates) > 0:
			m.tplPickIdx = (m.tplPickIdx + 1) % len(m.templates)
		case m.activeTab == tabQueue && len(m.pending) > 0:
			m.pendingIdx = (m.pendingIdx + 1) % len(m.pending)
			return m, m.ensureSelectedDetail()
		case m.activeTab == tabHistory && len(m.history) > 0:
			m.historyIdx = (m.historyIdx + 1) % len(m.history)
			return m, m.ensureSelectedDetail()
		case m.activeTab == tabTemplates && len(m.templates) > 0:
			m.tplIdx = (m.tplIdx + 1) % len(m.templates)
		}
		return m, nil
	case "opt1", "opt2", "opt3":
		ch := rune('1' + (action[len(action)-1] - '1'))
		if m.modal == modalSnippet {
			return m.handleSnippetModalKey(runeKey(ch))
		}
		if m.modal == modalExport {
			return m.handleExportModalKey(runeKey(ch))
		}
	case "next-img":
		if m.modal == modalImageViewer {
			return m.handleImageViewerKey(tea.KeyMsg{Type: tea.KeyRight})
		}
	case "open":
		if m.modal == modalImageViewer {
			return m.handleImageViewerKey(runeKey('o'))
		}
	case "reply":
		if m.activeTab == tabQueue {
			return m.handleQueueKey(tea.KeyMsg{Type: tea.KeyEnter})
		}
	case "mode":
		return m, m.cycleStreamMode()
	case "tool":
		return m, m.openToolModal()
	case "error":
		return m, m.openErrorModal()
	case "accept":
		return m, m.acceptSuggestion()
	case "image":
		return m, m.openImageViewer()
	case "copy":
		return m, m.copyDetailCmd()
	case "tpl":
		if m.composing {
			return m.handleComposerKey(tea.KeyMsg{Type: tea.KeyCtrlT})
		}
		return m.handleQueueKey(runeKey('T'))
	case "discard":
		return m.handleQueueKey(runeKey('d'))
	case "export":
		return m, m.openExportModal()
	case "resend":
		return m, m.resendSelectedCmd()
	case "requeue":
		return m.handleHistoryKey(runeKey('R'))
	case "new":
		return m.handleTemplatesKey(runeKey('n'))
	case "edit":
		return m.handleTemplatesKey(runeKey('e'))
	case "delete":
		return m.handleTemplatesKey(runeKey('d'))
	case "delay":
		return m.handleSettingsKey(runeKey('D'))
	case "timeout":
		return m.handleSettingsKey(runeKey('t'))
	case "theme":
		return m.handleSettingsKey(runeKey('p'))
	case "bell":
		return m.handleSettingsKey(runeKey('b'))
	case "apikey":
		return m.handleSettingsKey(runeKey('a'))
	case "snippet":
		return m.handleSettingsKey(runeKey('c'))
	case "rules":
		return m.handleSettingsKey(runeKey('u'))
	case "help":
		m.modal = modalHelp
		return m, nil
	case "quit":
		if m.sseCancel != nil {
			m.sseCancel()
		}
		return m, tea.Quit
	}
	return m, nil
}

func runeKey(r rune) tea.KeyMsg {
	return tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}}
}
