package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/lipgloss"
	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/store"
)

func (m *Model) resize() {
	bodyH := max(6, m.height-4)
	listW, detailW := m.paneWidths()
	m.filterInput.Width = max(8, listW-8)
	innerW := max(20, detailW-4)
	paneH := m.detailPaneHeight(bodyH)
	compH := 4
	if paneH < 14 {
		compH = 2
	}
	m.composer.SetWidth(innerW)
	m.composer.SetHeight(compH)
	m.tplBodyInput.SetWidth(max(24, min(70, m.width-14)))
	m.refreshViewport()
	if m.toolModal.open {
		m.syncToolDescViewport(false)
	}
}

func (m *Model) detailPaneHeight(bodyH int) int {
	if max(30, m.width) < 90 {
		listH := max(5, min(9, bodyH/3))
		return max(6, bodyH-listH)
	}
	return bodyH
}

func (m *Model) paneWidths() (listW, detailW int) {
	w := max(30, m.width)
	if w < 90 {
		return w, w
	}
	listW = max(28, min(40, w*32/100))
	detailW = max(30, w-listW)
	return listW, detailW
}

func (m *Model) refreshViewport() {
	_, detailW := m.paneWidths()
	innerW := max(20, detailW-4)
	bodyH := max(6, m.height-4)
	paneH := m.detailPaneHeight(bodyH)
	sel := m.selectedItem()
	if m.activeTab == tabQueue && sel != nil && sel.State == store.StatePending {
		extra := 0
		if m.detail != nil && m.detail.Request.ID == sel.ID && m.detail.Suggestion != nil {
			extra++
		}
		if len(m.stagedCalls[sel.ID]) > 0 {
			extra++
		}
		if m.locked[sel.ID] != "" {
			extra++
		}
		compH := m.composer.Height()
		// 2 border + 1 header + 1 replyLabel + compH + 1-line status bars
		m.viewport.Height = max(2, paneH-4-compH-extra)
	} else {
		// 2 border + 1 header
		m.viewport.Height = max(2, paneH-3)
	}
	m.viewport.Width = innerW
	m.viewport.SetContent(m.renderDetailContent(innerW))
}

// View renders the current screen.
func (m *Model) View() string {
	if m.width <= 0 {
		return ""
	}
	header := m.renderHeader()
	footer := m.renderFooter()
	bodyH := max(4, m.height-lipgloss.Height(header)-lipgloss.Height(footer))

	var body string
	switch m.activeTab {
	case tabQueue:
		body = m.renderRequestsTab(bodyH, false)
	case tabHistory:
		body = m.renderRequestsTab(bodyH, true)
	case tabTemplates:
		body = m.renderTemplatesTab(bodyH)
	case tabSettings:
		body = m.renderSettingsTab(bodyH)
	}

	if m.showHelp {
		body = m.overlay(body, m.renderHelpModal(), m.width, bodyH)
	} else if m.errorModal.open {
		body = m.overlay(body, m.renderErrorModal(), m.width, bodyH)
	} else if m.toolModal.open {
		body = m.overlay(body, m.renderToolModal(), m.width, bodyH)
	} else if m.tplPicking {
		body = m.overlay(body, m.renderTemplatePickerModal(), m.width, bodyH)
	} else if m.tplEditing {
		body = m.overlay(body, m.renderTemplateEditorModal(), m.width, bodyH)
	} else if m.modelEditing {
		body = m.overlay(body, m.renderModelEditorModal(), m.width, bodyH)
	} else if m.apiKeyEditing {
		body = m.overlay(body, m.renderAPIKeyEditorModal(), m.width, bodyH)
	} else if m.timeoutEditing {
		body = m.overlay(body, m.renderTimeoutEditorModal(), m.width, bodyH)
	} else if m.snippetOpen {
		body = m.overlay(body, m.renderSnippetModal(), m.width, bodyH)
	} else if m.exportOpen {
		body = m.overlay(body, m.renderExportModal(), m.width, bodyH)
	}

	return lipgloss.JoinVertical(lipgloss.Left, header, body, footer)
}

func (m *Model) renderHeader() string {
	tabs := []string{
		fmt.Sprintf("1 Queue (%d)", len(m.pending)),
		"2 History",
		"3 Templates",
		"4 Settings",
	}
	var tabBar []string
	for i, label := range tabs {
		if i == m.activeTab {
			tabBar = append(tabBar, m.theme.tabActive.Render(label))
		} else {
			tabBar = append(tabBar, m.theme.tabInactive.Render(label))
		}
	}

	status := m.theme.pillDisconnected.Render("● offline")
	if m.connected {
		status = m.theme.pillConnected.Render("● live")
	}

	metaText := m.serverLabel
	if m.meta != nil {
		op := "operator"
		if m.client != nil {
			op = m.client.Operator()
		}
		metaText = fmt.Sprintf("%s · %s · op:%s", m.serverLabel, m.meta.APIKeyMode, op)
		if m.meta.RulesPaused && m.meta.RulesFile != "" {
			metaText = "rules:paused · " + metaText
		} else if m.meta.AutoRules > 0 {
			metaText = fmt.Sprintf("rules:%d auto · %s", m.meta.AutoRules, metaText)
		}
	}

	left := lipgloss.JoinHorizontal(lipgloss.Center,
		m.theme.headerTitle.Render("HumanGPT"),
		"  ",
		strings.Join(tabBar, " "),
	)
	availMeta := m.width - 2 - lipgloss.Width(left) - 1 - lipgloss.Width(status) - 2
	right := status
	if availMeta >= 6 {
		right = status + "  " + m.theme.headerMeta.Render(truncate(metaText, availMeta))
	}
	gap := max(1, m.width-2-lipgloss.Width(left)-lipgloss.Width(right))
	line := left + strings.Repeat(" ", gap) + right
	return m.theme.headerBar.Width(max(20, m.width)).Render(line)
}

func (m *Model) renderFooter() string {
	var hints []string
	switch {
	case m.showHelp:
		hints = []string{"? / Esc", "close help"}
	case m.errorModal.open && m.errorModal.step == errorStepCustom:
		hints = []string{"Tab", "field", "Enter/Ctrl+S", "send", "Esc", "back"}
	case m.errorModal.open:
		hints = []string{"1-9 / Enter", "select", "j/k", "move", "Esc", "cancel"}
	case m.toolModal.open && m.toolModal.step == toolStepPicker && m.toolModal.descFocus:
		hints = []string{"j/k/↑/↓", "scroll desc", "PgUp/Dn", "page", "g/G", "top/end", "Tab/Esc", "back to list"}
	case m.toolModal.open && m.toolModal.step == toolStepPicker:
		hints = []string{"j/k", "pick", "Enter", "edit", "g", "auto-gen", "x", "undo", "Tab", "scroll desc", "Ctrl+S", "send", "Esc", "close"}
	case m.toolModal.open:
		hints = []string{"Tab", "field", "PgUp/Dn", "scroll desc", "Ctrl+G", "gen", "Ctrl+J", "raw/form", "Ctrl+E", "$EDITOR", "Ctrl+A", "+add", "Ctrl+S", "send", "Esc", "back"}
	case m.tplPicking:
		hints = []string{"j/k", "pick", "Enter", "insert", "Esc", "cancel"}
	case m.tplEditing || m.modelEditing:
		hints = []string{"Tab", "next field", "Ctrl+S", "save", "Esc", "cancel"}
	case m.apiKeyEditing:
		hints = []string{"Enter/Ctrl+S", "save", "Ctrl+G", "generate", "Esc", "cancel"}
	case m.timeoutEditing:
		hints = []string{"Enter/Ctrl+S", "save", "Esc", "cancel"}
	case m.snippetOpen:
		hints = []string{"1 / y", "copy Python", "2", "copy curl", "Esc", "close"}
	case m.exportOpen:
		hints = []string{"1 / y", "copy YAML", "2", "append file", "3", "save fixture", "Esc", "close"}
	case m.filtering:
		hints = []string{"Enter", "apply filter", "Esc", "clear"}
	case m.composing:
		hints = []string{"Ctrl+S / Alt+Enter", "send", "Ctrl+T", "template", "Ctrl+G", "JSON", "Esc", "stop typing"}
	case m.activeTab == tabQueue && m.detailFocus:
		hints = []string{"j/k/↑/↓", "scroll", "PgUp/Dn", "page", "g/G", "top/end", "Enter", "reply", "t", "tool", "e", "error", "Tab/Esc", "list", "?", "help"}
	case m.activeTab == tabQueue:
		hints = []string{"j/k", "move", "Tab", "scroll", "Enter", "reply", "t", "tool", "e", "error"}
		if m.detail != nil && m.detail.Suggestion != nil {
			hints = append(hints, "a", "accept")
		}
		hints = append(hints, "y", "copy", "T", "tpl", "d", "discard", "?", "help", "q", "quit")
	case m.activeTab == tabHistory && m.detailFocus:
		hints = []string{"j/k/↑/↓", "scroll", "PgUp/Dn", "page", "g/G", "top/end", "r", "raw", "y", "copy", "Tab/Esc", "list", "?", "help"}
	case m.activeTab == tabHistory:
		hints = []string{"j/k", "move", "Tab", "scroll", "E", "export", "f", "resend", "y", "copy", "R", "requeue", "?", "help", "q", "quit"}
	case m.activeTab == tabTemplates:
		hints = []string{"j/k", "move", "n", "new", "e", "edit", "d", "delete", "?", "help", "q", "quit"}
	case m.activeTab == tabSettings:
		hints = []string{"m", "mode", "+/-/D", "delay", "t", "timeout", "p", "theme", "b", "bell", "a/v", "key", "c", "snippet", "u/R", "rules", "?", "help"}
	}

	maxHintW := max(20, m.width-2)
	toast := ""
	if m.toast != "" {
		toast = m.theme.toastStyle(m.toastIsErr).Render(truncate(m.toast, max(12, maxHintW/2)))
		maxHintW = max(8, m.width-4-lipgloss.Width(toast))
	}
	var parts []string
	curW := 0
	for i := 0; i+1 < len(hints); i += 2 {
		seg := m.theme.keyHint.Render(hints[i]) + " " + m.theme.keyLabel.Render(hints[i+1])
		addW := lipgloss.Width(seg)
		if len(parts) > 0 {
			addW += 2
		}
		if curW+addW > maxHintW {
			break
		}
		parts = append(parts, seg)
		curW += addW
	}
	hintStr := strings.Join(parts, "  ")
	if toast != "" {
		hintStr = hintStr + "  " + toast
	}
	return m.theme.footerBar.Width(max(20, m.width)).Render(hintStr)
}

func (m *Model) renderRequestsTab(bodyH int, isHistory bool) string {
	listW, detailW := m.paneWidths()
	items := m.pending
	idx := m.pendingIdx
	filter := m.pendingFilter
	title := "QUEUE"
	if isHistory {
		items = m.history
		idx = m.historyIdx
		filter = m.historyFilter
		title = "HISTORY"
	}

	if m.width < 90 {
		listH := max(5, min(9, bodyH/3))
		detailH := max(6, bodyH-listH)
		listPane := m.renderRequestList(items, idx, filter, title, listW, listH)
		detailPane := m.renderRequestDetailPane(detailW, detailH, !isHistory)
		return lipgloss.JoinVertical(lipgloss.Left, listPane, detailPane)
	}

	listPane := m.renderRequestList(items, idx, filter, title, listW, bodyH)
	detailPane := m.renderRequestDetailPane(detailW, bodyH, !isHistory)
	return lipgloss.JoinHorizontal(lipgloss.Top, listPane, detailPane)
}

func (m *Model) renderRequestList(items []client.RequestItem, idx int, filter, title string, w, h int) string {
	innerW := max(12, w-4)
	var lines []string
	head := m.theme.sectionTitle.Render(fmt.Sprintf("%s (%d)", title, len(items)))
	if filter != "" && !m.filtering {
		head += " " + m.theme.muted.Render("["+filter+"]")
	}
	lines = append(lines, head)
	if m.filtering {
		lines = append(lines, m.filterInput.View())
	}

	maxRows := max(1, h-3-len(lines))
	if len(items) == 0 {
		empty := "Queue is empty. Waiting for /v1 calls..."
		if title == "HISTORY" {
			empty = "No finished requests yet."
		}
		lines = append(lines, "", m.theme.muted.Render(empty))
	} else {
		start := 0
		if idx >= maxRows {
			start = idx - maxRows + 1
		}
		end := min(len(items), start+maxRows)
		for i := start; i < end; i++ {
			it := items[i]
			tag := "chat"
			switch it.Endpoint {
			case openai.EndpointResponses:
				tag = "resp"
			case openai.EndpointCompletions:
				tag = "cmpl"
			}
			flags := ""
			if it.Stream {
				flags += " ~"
			}
			if len(it.Tools) > 0 {
				flags += fmt.Sprintf(" %dt", len(it.Tools))
			}
			if it.Images > 0 {
				flags += fmt.Sprintf(" %di", it.Images)
			}
			age := formatAge(it.CreatedAt)
			line1 := fmt.Sprintf("%-6s %-4s%s %s", shortID(it.ID), tag, flags, age)
			if it.ClaimedBy != nil && *it.ClaimedBy != "" && it.State == store.StatePending {
				line1 += " @" + *it.ClaimedBy
			}
			snip := it.Snippet
			if snip == "" {
				snip = it.Model
			}
			row := truncate(line1, innerW) + "\n" + m.theme.itemMeta.Render(truncate("  "+snip, innerW))
			if i == idx {
				row = m.theme.itemSelected.Width(innerW).Render(row)
			} else {
				row = m.theme.itemNormal.Width(innerW).Render(row)
			}
			lines = append(lines, row)
		}
	}

	return m.theme.paneStyle(!m.composing && !m.detailFocus).
		Width(max(12, w-2)).
		Height(max(4, h-2)).
		Render(strings.Join(lines, "\n"))
}

func (m *Model) renderRequestDetailPane(w, h int, allowCompose bool) string {
	innerW := max(16, w-4)
	sel := m.selectedItem()
	if sel == nil {
		msg := m.theme.muted.Render("Select a request to view its prompt and answer.")
		return m.theme.paneStyle(false).Width(max(16, w-2)).Height(max(4, h-2)).Render(msg)
	}

	header := fmt.Sprintf("%s  %s  %s  ~%d tok",
		m.theme.sectionTitle.Render(sel.ID),
		m.theme.stateBadge(sel.State).Render(sel.State),
		sel.Model,
		sel.PromptTokens,
	)
	if sel.ClaimedBy != nil && *sel.ClaimedBy != "" {
		header += "  " + m.theme.muted.Render("claimed:"+*sel.ClaimedBy)
	}
	if m.showRaw {
		header += "  " + m.theme.keyHint.Render("[RAW]")
	}
	if m.viewport.TotalLineCount() > m.viewport.Height {
		pct := int(m.viewport.ScrollPercent() * 100)
		badge := fmt.Sprintf("[%d%% · Tab scroll]", pct)
		if m.detailFocus {
			badge = fmt.Sprintf("[SCROLL %d%% · j/k/↑/↓ · Tab back]", pct)
		}
		header += "  " + m.theme.keyHint.Render(badge)
	}

	parts := []string{truncate(header, innerW), m.viewport.View()}

	if allowCompose && sel.State == store.StatePending {
		mode := sel.StreamMode
		if !sel.Stream {
			mode = "non-stream"
		} else if mode == openai.ModeCharChunk {
			mode = fmt.Sprintf("char-chunk · %dms grace", m.settings.ChunkDelayMS)
		}
		replyLabel := fmt.Sprintf("Reply (%s)", mode)
		if m.detail != nil && m.detail.Request.ID == sel.ID {
			if rf := openai.ParseResponseFormat(m.detail.Summary.ResponseFormat); rf.Kind != "" {
				replyLabel += " · " + rf.Kind + " (Ctrl+G skeleton)"
			}
		}
		if m.composing {
			replyLabel = m.theme.sectionTitle.Render(replyLabel + " — typing")
		} else {
			replyLabel = m.theme.muted.Render(replyLabel + " — Enter to type")
		}
		parts = append(parts, replyLabel)
		if m.detail != nil && m.detail.Request.ID == sel.ID && m.detail.Suggestion != nil {
			sug := m.detail.Suggestion
			summary := sug.Text
			if len(sug.ToolCalls) > 0 {
				names := make([]string, len(sug.ToolCalls))
				for i, tc := range sug.ToolCalls {
					names[i] = tc.Name
				}
				summary = "tool_calls: " + strings.Join(names, ", ")
			} else if sug.Refusal != "" {
				summary = "refusal: " + sug.Refusal
			} else if sug.Error != nil {
				summary = fmt.Sprintf("error %d", sug.Error.Status)
			}
			parts = append(parts, m.theme.lockedBox.Width(innerW).Render(
				truncate(strings.ReplaceAll(fmt.Sprintf("▸ suggestion (rule %q): %s [a]", sug.RuleName, summary), "\n", " "), max(16, innerW-2)),
			))
		}
		if staged := m.stagedCalls[sel.ID]; len(staged) > 0 {
			names := make([]string, len(staged))
			for i, c := range staged {
				names[i] = c.Name
			}
			parts = append(parts, m.theme.lockedBox.Width(innerW).Render(
				truncate(fmt.Sprintf("Tool calls (%d): %s (t to edit)", len(staged), strings.Join(names, ", ")), max(16, innerW-2)),
			))
		}
		if locked := m.locked[sel.ID]; locked != "" {
			clean := strings.ReplaceAll(locked, "\n", " ")
			maxRunes := max(16, innerW-8)
			if len([]rune(clean)) > maxRunes {
				r := []rune(clean)
				clean = "…" + string(r[len(r)-(maxRunes-1):])
			}
			parts = append(parts, m.theme.lockedBox.Width(innerW).Render("Sent: "+clean))
		}
		parts = append(parts, m.composer.View())
	}

	return m.theme.paneStyle(m.composing || m.detailFocus).
		Width(max(16, w-2)).
		Height(max(4, h-2)).
		Render(strings.Join(parts, "\n"))
}

func (m *Model) renderDetailContent(w int) string {
	if m.detail == nil {
		return m.theme.muted.Render("Loading request...")
	}
	if m.showRaw {
		var buf bytes.Buffer
		if json.Indent(&buf, m.detail.Body, "", "  ") == nil {
			return buf.String()
		}
		return string(m.detail.Body)
	}

	var b strings.Builder
	sum := m.detail.Summary

	callNames := map[string]string{}
	for _, msg := range sum.Messages {
		for _, tc := range msg.ToolCalls {
			if tc.ID != "" && tc.Name != "" {
				callNames[tc.ID] = tc.Name
			}
		}
	}

	choice := openai.ParseToolChoice(sum.ToolChoice)
	rf := openai.ParseResponseFormat(sum.ResponseFormat)
	var metaBadges []string
	if choice.Mode != openai.ToolChoiceAuto {
		label := "tool_choice: " + choice.Mode
		if choice.ForcedTool != "" {
			label = "tool_choice: " + choice.ForcedTool
		}
		metaBadges = append(metaBadges, m.theme.keyHint.Render("["+label+"]"))
	}
	if rf.Kind != "" {
		label := "response_format: " + rf.Kind
		if rf.Name != "" {
			label += " (" + rf.Name + ")"
		}
		metaBadges = append(metaBadges, m.theme.keyHint.Render("["+label+"]"))
	}
	if len(metaBadges) > 0 {
		b.WriteString(strings.Join(metaBadges, "  ") + "\n\n")
	}

	for _, msg := range sum.Messages {
		badge := m.theme.roleBadge(msg.Role).Render(msg.Role)
		if msg.ToolCallID != "" {
			if fnName := callNames[msg.ToolCallID]; fnName != "" {
				badge += " " + m.theme.keyHint.Render("<- "+fnName)
			}
			badge += " " + m.theme.muted.Render("call="+msg.ToolCallID)
		}
		b.WriteString(badge + "\n")
		if msg.Text != "" {
			text := msg.Text
			if msg.Role == "tool" || msg.ToolCallID != "" {
				var buf bytes.Buffer
				if json.Indent(&buf, []byte(strings.TrimSpace(text)), "", "  ") == nil {
					text = buf.String()
				}
			}
			b.WriteString(wrapText(text, max(16, w-2)) + "\n")
		}
		for _, img := range msg.Images {
			if strings.HasPrefix(img, "data:") {
				if preview, imgMeta, ok := RenderInlineImagePreview(img, min(40, max(12, w-8)), 8); ok {
					b.WriteString("  " + m.theme.muted.Render(fmt.Sprintf("[image] %s (o open)", imgMeta)) + "\n")
					b.WriteString(preview + "\n")
					continue
				}
				b.WriteString("  " + m.theme.muted.Render(fmt.Sprintf("[image] inline %d bytes (o open)", len(img))) + "\n")
				continue
			}
			b.WriteString("  " + m.theme.muted.Render("[image] "+truncate(img, max(16, w-16))+" (o open)") + "\n")
		}
		for _, tc := range msg.ToolCalls {
			b.WriteString("  " + m.theme.keyHint.Render("-> "+tc.Name) + " " + tc.Arguments + "\n")
		}
		b.WriteString("\n")
	}

	if len(sum.Tools) > 0 {
		b.WriteString(m.theme.sectionTitle.Render("Tools offered") + "\n")
		for _, t := range sum.Tools {
			b.WriteString("  • " + m.theme.keyHint.Render(t.Name) + "\n")
			if t.Description != "" {
				b.WriteString("    " + strings.ReplaceAll(wrapText(t.Description, max(16, w-6)), "\n", "\n    ") + "\n")
			}
		}
		b.WriteString("\n")
	}

	if len(m.detail.Response) > 0 && string(m.detail.Response) != "null" {
		b.WriteString(m.theme.sectionTitle.Render("Response") + "\n")
		var buf bytes.Buffer
		if json.Indent(&buf, m.detail.Response, "", "  ") == nil {
			b.WriteString(buf.String())
		} else {
			b.WriteString(string(m.detail.Response))
		}
	}

	return strings.TrimRight(b.String(), "\n")
}

func (m *Model) renderTemplatesTab(bodyH int) string {
	w := max(30, m.width-2)
	innerW := max(20, w-2)
	var b strings.Builder
	b.WriteString(m.theme.sectionTitle.Render(fmt.Sprintf("Templates (%d)", len(m.templates))) + "\n\n")
	if len(m.templates) == 0 {
		b.WriteString(m.theme.muted.Render("No templates saved yet. Press n to create one."))
	} else {
		maxRows := max(2, bodyH-4)
		start, end := visibleWindow(len(m.templates), m.tplIdx, maxRows)
		for i := start; i < end; i++ {
			t := m.templates[i]
			line := fmt.Sprintf("%-20s  %s", truncate(t.Name, 20), truncate(strings.ReplaceAll(t.Body, "\n", " "), max(10, innerW-24)))
			if i == m.tplIdx {
				b.WriteString(m.theme.itemSelected.Width(innerW).Render(line) + "\n")
			} else {
				b.WriteString(m.theme.itemNormal.Width(innerW).Render(line) + "\n")
			}
		}
	}
	return m.theme.paneFocused.Width(w).Height(max(4, bodyH-2)).Render(b.String())
}

func (m *Model) renderSettingsTab(bodyH int) string {
	w := max(30, m.width-2)
	innerW := max(20, w-2)
	var b strings.Builder
	b.WriteString(m.theme.sectionTitle.Render("Stream & Queue Settings") + "\n")
	b.WriteString(fmt.Sprintf("  Default mode (m):     %s  %s\n", m.theme.keyHint.Render(m.settings.StreamMode), m.theme.muted.Render("(word-chunk / char-chunk / once)")))
	b.WriteString(fmt.Sprintf("  Chunk delay (+/-, D): %d ms  %s\n", m.settings.ChunkDelayMS, m.theme.muted.Render("(presets: 0/150/300/500/1000)")))
	timeoutLabel := fmt.Sprintf("%ds", m.settings.RequestTimeoutS)
	if m.settings.RequestTimeoutS == 0 {
		timeoutLabel = "disabled (0s)"
	}
	b.WriteString(fmt.Sprintf("  Request timeout (t):  %s\n", m.theme.keyHint.Render(timeoutLabel)))
	themeLabel := m.settings.Theme
	if themeLabel == "" {
		themeLabel = "dark"
	}
	bellLabel := "off"
	if m.settings.Bell {
		bellLabel = "on"
	}
	b.WriteString(fmt.Sprintf("  Theme (p) / Bell (b): %s / %s\n\n", m.theme.keyHint.Render(themeLabel), m.theme.keyHint.Render(bellLabel)))

	b.WriteString(m.theme.sectionTitle.Render("API Authentication & Connect") + "\n")
	b.WriteString(fmt.Sprintf("  API key (a):          %s  %s\n", m.theme.keyHint.Render(m.displayAPIKey()), m.theme.muted.Render("(v show/hide · Y copy · c snippet)")))
	if m.meta != nil && m.meta.RulesFile != "" {
		rulesStatus := "active"
		if m.settings.RulesPaused {
			rulesStatus = "paused"
		}
		b.WriteString(fmt.Sprintf("  Rules (u pause, R):   %s (%s · %d auto)\n", m.theme.keyHint.Render(rulesStatus), truncate(m.meta.RulesFile, max(16, innerW-40)), m.meta.AutoRules))
	} else {
		b.WriteString(fmt.Sprintf("  Rules (u pause, R):   %s\n", m.theme.muted.Render("none loaded (start with --rules <file>)")))
	}
	b.WriteString("\n")

	b.WriteString(m.theme.sectionTitle.Render(fmt.Sprintf("Models (%d)", len(m.models))) + "\n")
	maxModelRows := max(2, bodyH-15)
	start, end := visibleWindow(len(m.models), m.settingsIdx, maxModelRows)
	for i := start; i < end; i++ {
		mod := m.models[i]
		line := fmt.Sprintf("%-24s  %-10s  %s", truncate(mod.ID, 24), mod.OwnedBy, truncate(mod.Description, max(10, innerW-40)))
		if i == m.settingsIdx {
			b.WriteString(m.theme.itemSelected.Width(innerW).Render(line) + "\n")
		} else {
			b.WriteString(m.theme.itemNormal.Width(innerW).Render(line) + "\n")
		}
	}
	return m.theme.paneFocused.Width(w).Height(max(4, bodyH-2)).Render(b.String())
}

func (m *Model) renderHelpModal() string {
	maxW := max(40, m.width-8)
	rawLines := []string{
		"HumanGPT TUI Help",
		"",
		"Tabs:          1 Queue · 2 History · 3 Templates · 4 Settings",
		"Queue:         j/k move · Tab/l scroll · Enter reply · t tool · e error · a/y/o/d/x",
		"Scroll pane:   j/k/↑/↓ line · PgUp/PgDn/Ctrl+U/D page · g/G top/end · Tab/Esc back",
		"Replying:      Ctrl+S / Alt+Enter send · Ctrl+T template · Ctrl+G JSON · Esc exit",
		"Tool modal:    Enter form · Tab scroll desc · g gen · Ctrl+J raw · Ctrl+E $EDITOR",
		"History:       j/k move · Tab/l scroll · E export · f resend · y copy · R requeue",
		"Templates:     n new · e edit · d delete",
		"Settings:      m mode · +/-/D delay · t timeout · p theme · b bell · a/v/Y key · c · u/R",
		"",
		"Press ? or Esc to close.",
	}
	for i, l := range rawLines {
		if i == 0 {
			rawLines[i] = m.theme.sectionTitle.Render(truncate(l, maxW))
		} else {
			rawLines[i] = truncate(l, maxW)
		}
	}
	return m.theme.modalBox.Width(min(88, maxW+4)).Render(strings.Join(rawLines, "\n"))
}

func (m *Model) renderTemplatePickerModal() string {
	var lines []string
	lines = append(lines, m.theme.sectionTitle.Render("Insert Template"), "")
	maxRows := max(2, m.height-12)
	start, end := visibleWindow(len(m.templates), m.tplPickIdx, maxRows)
	for i := start; i < end; i++ {
		t := m.templates[i]
		line := fmt.Sprintf("%-18s  %s", truncate(t.Name, 18), truncate(strings.ReplaceAll(t.Body, "\n", " "), 36))
		if i == m.tplPickIdx {
			lines = append(lines, m.theme.itemSelected.Render(line))
		} else {
			lines = append(lines, m.theme.itemNormal.Render(line))
		}
	}
	lines = append(lines, "", m.theme.muted.Render("Enter insert · Esc cancel"))
	return m.theme.modalBox.Render(strings.Join(lines, "\n"))
}

func (m *Model) renderTemplateEditorModal() string {
	lines := []string{
		m.theme.sectionTitle.Render("Edit Template"),
		"",
		m.tplNameInput.View(),
		"",
		m.tplBodyInput.View(),
		"",
		m.theme.muted.Render("Tab switch field · Ctrl+S save · Esc cancel"),
	}
	return m.theme.modalBox.Render(strings.Join(lines, "\n"))
}

func (m *Model) renderModelEditorModal() string {
	title := "Edit Model"
	if m.modelAdding {
		title = "Add Model"
	}
	lines := []string{
		m.theme.sectionTitle.Render(title),
		"",
		m.modelIDInput.View(),
		m.modelDescInput.View(),
		"",
		m.theme.muted.Render("Tab switch field · Enter/Ctrl+S save · Esc cancel"),
	}
	return m.theme.modalBox.Render(strings.Join(lines, "\n"))
}

func (m *Model) displayAPIKey() string {
	key := strings.TrimSpace(m.settings.APIKey)
	if key == "" {
		return "none (any key accepted)"
	}
	if m.showAPIKey {
		return key
	}
	if len(key) <= 8 {
		return strings.Repeat("•", len(key))
	}
	return key[:4] + "…" + key[len(key)-4:]
}

func (m *Model) renderAPIKeyEditorModal() string {
	lines := []string{
		m.theme.sectionTitle.Render("Set API Key"),
		m.theme.muted.Render("Requests to /v1/* must send Authorization: Bearer <key>. Leave empty to accept any key."),
		"",
		m.apiKeyInput.View(),
		"",
		m.theme.muted.Render("Enter / Ctrl+S save · Ctrl+G generate random · Esc cancel"),
	}
	return m.theme.modalBox.Width(min(72, max(48, m.width-8))).Render(strings.Join(lines, "\n"))
}

func (m *Model) renderTimeoutEditorModal() string {
	lines := []string{
		m.theme.sectionTitle.Render("Set Request Timeout"),
		m.theme.muted.Render("Seconds a parked request waits before returning 504 (0 = never expire)."),
		"",
		m.timeoutInput.View(),
		"",
		m.theme.muted.Render("Enter / Ctrl+S save · Esc cancel"),
	}
	return m.theme.modalBox.Width(min(68, max(44, m.width-8))).Render(strings.Join(lines, "\n"))
}

func (m *Model) buildQuickSnippets() (py, curlCmd string) {
	base := "http://127.0.0.1:8000/v1"
	if m.meta != nil && strings.TrimSpace(m.meta.APIBaseURL) != "" {
		base = m.meta.APIBaseURL
	}
	model := "human-gpt"
	if len(m.models) > 0 && m.models[0].ID != "" {
		model = m.models[0].ID
	}
	key := strings.TrimSpace(m.settings.APIKey)
	if key == "" {
		key = "sk-any"
	}
	py = fmt.Sprintf(
		"from openai import OpenAI\n\nclient = OpenAI(api_key=%q, base_url=%q)\nresp = client.chat.completions.create(\n    model=%q,\n    messages=[{\"role\": \"user\", \"content\": \"Hello!\"}],\n)\nprint(resp.choices[0].message.content)",
		key, base, model,
	)
	curlCmd = fmt.Sprintf(
		"curl %s/chat/completions \\\n  -H 'Content-Type: application/json' \\\n  -H 'Authorization: Bearer %s' \\\n  -d '{\"model\":%q,\"messages\":[{\"role\":\"user\",\"content\":\"Hello!\"}]}'",
		base, key, model,
	)
	return py, curlCmd
}

func (m *Model) renderSnippetModal() string {
	modalW := min(80, max(50, m.width-6))
	py, curlCmd := m.buildQuickSnippets()
	lines := []string{
		m.theme.sectionTitle.Render("Quick Connect Snippets"),
		m.theme.keyHint.Render("[1 / y] Python (openai SDK):"),
		truncate(strings.ReplaceAll(py, "\n", "  "), modalW-6),
		m.theme.keyHint.Render("[2] curl:"),
		wrapText(curlCmd, modalW-6),
		m.theme.muted.Render("1 / y copy Python · 2 copy curl · Esc close"),
	}
	return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
}

func (m *Model) renderExportModal() string {
	lines := []string{
		m.theme.sectionTitle.Render("Export Answered Request"),
		m.theme.muted.Render("Target: " + shortID(m.detail.Request.ID)),
		"",
		m.theme.itemNormal.Render("[1 / y] Copy YAML auto rule to clipboard"),
		m.theme.itemNormal.Render("[2]     Append YAML rule to " + m.exportRulePath()),
		m.theme.itemNormal.Render("[3]     Save replay fixture to ./fixtures/"),
		"",
		m.theme.muted.Render("1-3 / y export · Esc cancel"),
	}
	return m.theme.modalBox.Width(min(64, max(44, m.width-8))).Render(strings.Join(lines, "\n"))
}

func copyRequestDetailText(d *client.RequestDetail, showRaw bool) string {
	if showRaw {
		var buf bytes.Buffer
		if json.Indent(&buf, d.Body, "", "  ") == nil {
			return buf.String()
		}
		return string(d.Body)
	}
	var b strings.Builder
	for _, msg := range d.Summary.Messages {
		fmt.Fprintf(&b, "[%s]\n%s\n\n", msg.Role, msg.Text)
	}
	if len(d.Response) > 0 && string(d.Response) != "null" {
		var buf bytes.Buffer
		if json.Indent(&buf, d.Response, "", "  ") == nil {
			fmt.Fprintf(&b, "[response]\n%s\n", buf.String())
		} else {
			fmt.Fprintf(&b, "[response]\n%s\n", string(d.Response))
		}
	}
	return strings.TrimSpace(b.String())
}

func (m *Model) overlay(_, modal string, w, h int) string {
	return lipgloss.Place(max(20, w), max(6, h), lipgloss.Center, lipgloss.Center, modal)
}

func truncate(s string, maxLen int) string {
	if maxLen <= 0 {
		return ""
	}
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	if maxLen == 1 {
		return "…"
	}
	return string(r[:maxLen-1]) + "…"
}

func wrapText(s string, width int) string {
	if width <= 0 {
		return s
	}
	var out []string
	for _, para := range strings.Split(s, "\n") {
		if para == "" {
			out = append(out, "")
			continue
		}
		for len([]rune(para)) > width {
			r := []rune(para)
			split := -1
			for i := min(width, len(r)-1); i > 0; i-- {
				if r[i] == ' ' {
					split = i
					break
				}
			}
			if split > 0 {
				out = append(out, strings.TrimRight(string(r[:split]), " "))
				para = strings.TrimLeft(string(r[split+1:]), " ")
			} else {
				out = append(out, string(r[:width]))
				para = string(r[width:])
			}
		}
		if para != "" {
			out = append(out, para)
		}
	}
	return strings.Join(out, "\n")
}

func formatAge(createdAt float64) string {
	if createdAt <= 0 {
		return "0s"
	}
	d := time.Since(time.Unix(0, int64(createdAt*1e9)))
	if d < 0 {
		d = 0
	}
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	default:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
}
