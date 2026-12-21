package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/store"
)

func (m *Model) composerHeight(paneH, extra int) int {
	if m.composerExpanded {
		compH := max(8, paneH/2)
		maxAllowed := max(4, paneH-6-extra)
		if compH > maxAllowed {
			compH = maxAllowed
		}
		if compH < 2 {
			return 2
		}
		return compH
	}
	if paneH < 14 {
		return 2
	}
	return 4
}

func (m *Model) resize() {
	bodyH := max(6, m.height-4)
	listW, detailW := m.paneWidths()
	m.filterInput.Width = max(8, listW-10)
	innerW := max(20, detailW-4)
	paneH := m.detailPaneHeight(bodyH)
	m.composer.SetWidth(innerW)
	m.composer.SetHeight(m.composerHeight(paneH, 0))
	m.reasoningInput.SetWidth(max(24, min(70, m.width-14)))
	m.reasoningInput.SetHeight(max(4, min(10, m.height-12)))
	modalInputW := max(24, min(68, m.width-16))
	m.tplNameInput.Width = max(16, modalInputW-6)
	m.tplBodyInput.SetWidth(max(24, min(70, m.width-14)))
	m.tplBodyInput.SetHeight(max(4, min(10, m.height-14)))
	m.modelIDInput.Width = max(16, modalInputW-10)
	m.modelDescInput.Width = max(16, modalInputW-10)
	m.modelPriceInput.Width = max(16, modalInputW-10)
	m.modelCtxInput.Width = max(12, modalInputW-10)
	m.apiKeyInput.Width = max(16, min(64, m.width-12)-6)
	m.timeoutInput.Width = max(12, min(48, m.width-26))
	m.syncErrorModalWidths()
	m.refreshViewport()
	if m.modal == modalTool {
		m.syncToolDescViewport(false)
	}
}

func (m *Model) detailPaneHeight(bodyH int) int {
	if max(30, m.width) < 90 {
		listH := max(6, min(9, bodyH/3))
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
		if strings.TrimSpace(m.reasoningDrafts[sel.ID]) != "" {
			extra++
		}
		compH := m.composerHeight(paneH, extra)
		m.composer.SetHeight(compH)
		// 2 border + 1 header + 1 replyLabel + compH + 1-line status bars
		m.viewport.Height = max(2, paneH-4-compH-extra)
	} else {
		// 2 border + 1 header
		m.viewport.Height = max(2, paneH-3)
	}
	m.viewport.Width = innerW
	m.detailBaseContent = m.renderDetailContent(innerW)
	m.renderDetailViewportContent()
}

func (m *Model) mark(key, content string) string {
	return m.zones.mark(key, content)
}

func (m *Model) renderDetailViewportContent() {
	yOff := m.viewport.YOffset
	content := m.detailBaseContent
	if m.selection.target == selDetail && m.selection.active() {
		start, end := m.selection.bounds()
		content = applyTextSelection(content, start, end, lipgloss.NewStyle().Reverse(true))
	}
	m.viewport.SetContent(content)
	m.viewport.SetYOffset(yOff)
}

// View renders the current screen.
func (m *Model) View() string {
	if m.width <= 0 {
		return ""
	}
	m.zones.beginFrame()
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

	switch m.modal {
	case modalHelp:
		body = m.overlay(body, m.mark("modal:box", m.renderHelpModal()), m.width, bodyH)
	case modalError:
		body = m.overlay(body, m.mark("modal:box", m.renderErrorModal()), m.width, bodyH)
	case modalTool:
		body = m.overlay(body, m.mark("modal:box", m.renderToolModal()), m.width, bodyH)
	case modalTplPicker:
		body = m.overlay(body, m.mark("modal:box", m.renderTemplatePickerModal()), m.width, bodyH)
	case modalTplEditor:
		body = m.overlay(body, m.mark("modal:box", m.renderTemplateEditorModal()), m.width, bodyH)
	case modalModelEditor:
		body = m.overlay(body, m.mark("modal:box", m.renderModelEditorModal()), m.width, bodyH)
	case modalAPIKey:
		body = m.overlay(body, m.mark("modal:box", m.renderAPIKeyEditorModal()), m.width, bodyH)
	case modalTimeout:
		body = m.overlay(body, m.mark("modal:box", m.renderTimeoutEditorModal()), m.width, bodyH)
	case modalSnippet:
		body = m.overlay(body, m.mark("modal:box", m.renderSnippetModal()), m.width, bodyH)
	case modalExport:
		body = m.overlay(body, m.mark("modal:box", m.renderExportModal()), m.width, bodyH)
	case modalImageViewer:
		body = m.overlay(body, m.mark("modal:box", m.renderImageViewerModal()), m.width, bodyH)
	case modalConfirm:
		body = m.overlay(body, m.mark("modal:box", m.renderConfirmModal()), m.width, bodyH)
	case modalReasoning:
		body = m.overlay(body, m.mark("modal:box", m.renderReasoningModal()), m.width, bodyH)
	}

	return m.zones.scan(lipgloss.JoinVertical(lipgloss.Left, header, body, footer))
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
		var rendered string
		if i == m.activeTab {
			rendered = m.theme.tabActive.Render(label)
		} else {
			rendered = m.theme.tabInactive.Render(label)
		}
		tabBar = append(tabBar, m.mark(fmt.Sprintf("tab:%d", i), rendered))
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

type footerHint struct {
	key, label, action string
}

func (m *Model) renderFooter() string {
	var hints []footerHint
	switch {
	case m.selection.active():
		hints = []footerHint{
			{"y / right-click", "copy selection", "copy-sel"},
			{"Esc", "clear", "clear-sel"},
		}
	case m.modal == modalHelp:
		hints = []footerHint{{"? / Esc", "close help", "esc"}}
	case m.modal == modalError && m.errorModal.step == errorStepCustom:
		hints = []footerHint{{"Tab", "field", "next-field"}, {"Enter/Ctrl+S", "send", "send"}, {"Esc", "back", "esc"}}
	case m.modal == modalError:
		hints = []footerHint{{"1-9 / Enter", "select", "enter"}, {"j/k", "move", "down"}, {"Esc", "cancel", "esc"}}
	case m.modal == modalTool && m.toolModal.step == toolStepPicker && m.toolModal.descFocus:
		hints = []footerHint{{"j/k/↑/↓", "scroll desc", "scroll-down"}, {"PgUp/Dn", "page", "pgdn"}, {"g/G", "top/end", "top"}, {"Tab/Esc", "back to list", "esc"}}
	case m.modal == modalTool && m.toolModal.step == toolStepPicker:
		hints = []footerHint{{"j/k", "pick", "down"}, {"Enter", "edit", "enter"}, {"g", "auto-gen", "gen"}, {"x", "undo", "undo"}, {"Tab", "scroll desc", "tab"}, {"Ctrl+S", "send", "send"}, {"Esc", "close", "esc"}}
	case m.modal == modalTool:
		hints = []footerHint{{"Tab", "field", "next-field"}, {"PgUp/Dn", "scroll desc", "pgdn"}, {"Ctrl+G", "gen", "gen"}, {"Ctrl+J", "raw/form", "raw"}, {"Ctrl+E", "editor", "editor"}, {"Ctrl+A", "+add", "add"}, {"Ctrl+S", "send", "send"}, {"Esc", "back", "esc"}}
	case m.modal == modalTplPicker:
		hints = []footerHint{{"j/k", "pick", "down"}, {"Enter", "insert", "enter"}, {"Esc", "cancel", "esc"}}
	case m.modal == modalTplEditor || m.modal == modalModelEditor:
		hints = []footerHint{{"Tab", "next field", "next-field"}, {"Ctrl+S", "save", "send"}, {"Esc", "cancel", "esc"}}
	case m.modal == modalAPIKey:
		hints = []footerHint{{"Enter/Ctrl+S", "save", "send"}, {"Ctrl+G", "generate", "gen"}, {"Esc", "cancel", "esc"}}
	case m.modal == modalTimeout:
		hints = []footerHint{{"Enter/Ctrl+S", "save", "send"}, {"Esc", "cancel", "esc"}}
	case m.modal == modalSnippet:
		hints = []footerHint{{"1 / y", "copy Python", "opt1"}, {"2", "copy curl", "opt2"}, {"Esc", "close", "esc"}}
	case m.modal == modalExport:
		hints = []footerHint{{"1 / y", "copy YAML", "opt1"}, {"2", "append file", "opt2"}, {"3", "save fixture", "opt3"}, {"Esc", "close", "esc"}}
	case m.modal == modalImageViewer:
		hints = []footerHint{{"←/→", "prev/next", "next-img"}, {"o", "open external", "open"}, {"v / Esc", "close", "esc"}}
	case m.modal == modalConfirm:
		hints = []footerHint{{"y / Enter", "confirm", "confirm-yes"}, {"n / Esc", "cancel", "confirm-no"}}
	case m.modal == modalReasoning:
		hints = []footerHint{{"Ctrl+S", "save", "send"}, {"Esc", "cancel", "esc"}}
	case m.filtering:
		hints = []footerHint{{"Enter", "apply filter", "enter"}, {"Esc", "clear", "esc"}}
	case m.composing:
		hints = []footerHint{{"Ctrl+S / Alt+Enter", "send", "send"}, {"Ctrl+T", "template", "tpl"}, {"Ctrl+G", "JSON", "gen"}, {"Esc", "stop typing", "esc"}}
	case m.activeTab == tabQueue && m.detailFocus:
		hints = []footerHint{{"j/k/↑/↓", "scroll", "scroll-down"}, {"PgUp/Dn", "page", "pgdn"}, {"g/G", "top/end", "top"}, {"Enter", "reply", "reply"}, {"t", "tool", "tool"}, {"e", "error", "error"}, {"Tab/Esc", "list", "esc"}, {"?", "help", "help"}}
	case m.activeTab == tabQueue:
		hints = []footerHint{{"j/k", "move", "down"}, {"Tab", "scroll", "tab"}, {"Enter", "reply", "reply"}, {"m", "mode", "mode"}, {"t", "tool", "tool"}, {"e", "error", "error"}}
		if m.detail != nil && m.detail.Suggestion != nil {
			hints = append(hints, footerHint{"a", "accept", "accept"})
		}
		if sel := m.selectedItem(); sel != nil && sel.Images > 0 {
			hints = append(hints, footerHint{"v", "image", "image"})
		}
		hints = append(hints, footerHint{"y", "copy", "copy"}, footerHint{"T", "tpl", "tpl"}, footerHint{"d", "discard", "discard"}, footerHint{"?", "help", "help"}, footerHint{"q", "quit", "quit"})
	case m.activeTab == tabHistory && m.detailFocus:
		hints = []footerHint{{"j/k/↑/↓", "scroll", "scroll-down"}, {"PgUp/Dn", "page", "pgdn"}, {"g/G", "top/end", "top"}, {"r", "raw", "raw"}, {"y", "copy", "copy"}, {"Tab/Esc", "list", "esc"}, {"?", "help", "help"}}
	case m.activeTab == tabHistory:
		hints = []footerHint{{"j/k", "move", "down"}, {"Tab", "scroll", "tab"}, {"E", "export", "export"}, {"f", "resend", "resend"}, {"y", "copy", "copy"}}
		if sel := m.selectedItem(); sel != nil && sel.Images > 0 {
			hints = append(hints, footerHint{"v", "image", "image"})
		}
		hints = append(hints, footerHint{"R", "requeue", "requeue"}, footerHint{"?", "help", "help"}, footerHint{"q", "quit", "quit"})
	case m.activeTab == tabTemplates:
		hints = []footerHint{{"j/k", "move", "down"}, {"n", "new", "new"}, {"e", "edit", "edit"}, {"d", "delete", "delete"}, {"?", "help", "help"}, {"q", "quit", "quit"}}
	case m.activeTab == tabSettings:
		hints = []footerHint{{"m", "mode", "mode"}, {"+/-/D", "delay", "delay"}, {"t", "timeout", "timeout"}, {"p", "theme", "theme"}, {"b", "bell", "bell"}, {"a/v", "key", "apikey"}, {"c", "snippet", "snippet"}, {"u/R", "rules", "rules"}, {"?", "help", "help"}}
	}

	maxHintW := max(20, m.width-2)
	toast := ""
	if m.toast != "" {
		toast = m.theme.toastStyle(m.toastIsErr).Render(truncate(m.toast, max(12, maxHintW/2)))
		maxHintW = max(8, m.width-4-lipgloss.Width(toast))
	}
	var parts []string
	curW := 0
	for _, h := range hints {
		seg := m.theme.keyHint.Render(h.key) + " " + m.theme.keyLabel.Render(h.label)
		addW := lipgloss.Width(seg)
		if len(parts) > 0 {
			addW += 2
		}
		if curW+addW > maxHintW {
			break
		}
		parts = append(parts, m.mark("footer:"+h.action, seg))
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
		listH := max(6, min(9, bodyH/3))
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
	innerH := max(1, h-2)
	headLines := 1
	if m.filtering {
		headLines = 2
	}
	availLines := max(0, innerH-headLines)
	maxRows := max(1, availLines/2)
	start, end := visibleWindow(len(items), idx, maxRows)

	var lines []string
	head := m.theme.sectionTitle.Render(fmt.Sprintf("%s (%d)", title, len(items)))
	if len(items) > maxRows {
		head += m.theme.muted.Render(fmt.Sprintf(" %d-%d", start+1, end))
	}
	if filter != "" && !m.filtering {
		head += " " + m.theme.muted.Render("["+filter+"]")
	}
	if title == "HISTORY" && m.historyStatus != "" {
		head += " " + m.theme.keyHint.Render("[status:"+m.historyStatus+"]")
	}
	lines = append(lines, truncate(head, innerW))
	if m.filtering {
		lines = append(lines, truncate(m.filterInput.View(), innerW))
	}

	if len(items) == 0 {
		empty := "Queue is empty. Waiting for /v1 calls..."
		if title == "HISTORY" {
			empty = "No finished requests yet."
		}
		if availLines >= 2 {
			lines = append(lines, "", m.theme.muted.Render(truncate(empty, innerW)))
		} else if availLines == 1 {
			lines = append(lines, m.theme.muted.Render(truncate(empty, innerW)))
		}
	} else if availLines >= 2 {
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
			age := formatAgeAt(it.CreatedAt, m.now())
			line1 := fmt.Sprintf("%-6s %-4s%s %s", shortID(it.ID), tag, flags, age)
			if it.State == store.StatePending {
				if rem, warn, ok := m.formatTimeoutRemaining(it.CreatedAt); ok {
					if warn {
						line1 += " " + m.theme.toastError.Render(rem)
					} else {
						line1 += " " + m.theme.muted.Render(rem)
					}
				}
				if !it.LiveClient {
					line1 += " " + m.theme.toastError.Render("[no client]")
				}
			}
			if it.ClaimedBy != nil && *it.ClaimedBy != "" && it.State == store.StatePending {
				line1 += " @" + *it.ClaimedBy
			}
			line1 = strings.Join(strings.Fields(line1), " ")
			snip := strings.Join(strings.Fields(it.Snippet), " ")
			if snip == "" {
				snip = strings.Join(strings.Fields(it.Model), " ")
			}
			row := truncate(line1, innerW) + "\n" + m.theme.itemMeta.Render(truncate("  "+snip, innerW))
			if i == idx {
				row = m.theme.itemSelected.Width(innerW).Render(row)
			} else {
				row = m.theme.itemNormal.Width(innerW).Render(row)
			}
			lines = append(lines, m.mark(fmt.Sprintf("list:%d", i), row))
		}
	} else if availLines == 1 {
		i := clampIdx(idx, len(items))
		it := items[i]
		snip := strings.Join(strings.Fields(it.Snippet), " ")
		if snip == "" {
			snip = strings.Join(strings.Fields(it.Model), " ")
		}
		row := truncate(shortID(it.ID)+" "+snip, innerW)
		lines = append(lines, m.mark(fmt.Sprintf("list:%d", i), m.theme.itemSelected.Width(innerW).Render(row)))
	}

	return m.mark("list:pane", m.theme.paneStyle(!m.composing && !m.detailFocus).
		Width(max(12, w-2)).
		Height(max(4, h-2)).
		Render(strings.Join(lines, "\n")))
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
	if sel.Images > 0 {
		header += "  " + m.theme.keyHint.Render(fmt.Sprintf("[%d img]", sel.Images))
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
	if sel.State == store.StatePending {
		if !sel.LiveClient {
			header += "  " + m.theme.toastError.Render("[no client]")
		}
		if rem, warn, ok := m.formatTimeoutRemaining(sel.CreatedAt); ok {
			if warn {
				header += "  " + m.theme.toastError.Render("["+rem+"]")
			} else {
				header += "  " + m.theme.muted.Render("["+rem+"]")
			}
		}
	}

	parts := []string{truncate(header, innerW), m.mark("detail:vp", m.viewport.View())}

	if allowCompose && sel.State == store.StatePending {
		mode := m.effectiveStreamMode(sel)
		if !sel.Stream {
			mode = "non-stream"
		} else if mode == openai.ModeCharChunk {
			mode = fmt.Sprintf("char-chunk · %dms grace · m mode", m.settings.CharGraceMS)
		} else {
			mode = fmt.Sprintf("%s · m mode", mode)
		}
		replyLabel := fmt.Sprintf("Reply (%s)", mode)
		if m.detail != nil && m.detail.Request.ID == sel.ID {
			if rf := openai.ParseResponseFormat(m.detail.Summary.ResponseFormat); rf.Kind != "" {
				replyLabel += " · " + rf.Kind + " (Ctrl+G skeleton)"
			}
		}
		expandHint := "z expand"
		if m.composerExpanded {
			expandHint = "z shrink"
		}
		if m.composing {
			replyLabel = m.theme.sectionTitle.Render(truncate(replyLabel+" — typing · Ctrl+E editor · Alt+z "+strings.TrimPrefix(expandHint, "z "), innerW))
		} else {
			replyLabel = m.theme.muted.Render(truncate(replyLabel+" — Enter to type · "+expandHint, innerW))
		}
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
			parts = append(parts, m.mark("detail:suggestion", m.theme.lockedBox.Width(innerW).Render(
				truncate(strings.ReplaceAll(fmt.Sprintf("▸ suggestion (rule %q): %s [a]", sug.RuleName, summary), "\n", " "), max(16, innerW-2)),
			)))
		}
		if staged := m.stagedCalls[sel.ID]; len(staged) > 0 {
			names := make([]string, len(staged))
			for i, c := range staged {
				names[i] = c.Name
			}
			parts = append(parts, m.mark("detail:staged", m.theme.lockedBox.Width(innerW).Render(
				truncate(fmt.Sprintf("Tool calls (%d): %s (t to edit)", len(staged), strings.Join(names, ", ")), max(16, innerW-2)),
			)))
		}
		if rDraft := strings.TrimSpace(m.reasoningDrafts[sel.ID]); rDraft != "" {
			oneLine := strings.Join(strings.Fields(rDraft), " ")
			parts = append(parts, m.mark("detail:reasoning", m.theme.lockedBox.Width(innerW).Render(
				truncate(fmt.Sprintf("Reasoning (%d chars): %s (R to edit)", len(rDraft), oneLine), max(16, innerW-2)),
			)))
		}
		compView := m.composer.View()
		if locked := m.locked[sel.ID]; locked != "" {
			compView = m.renderInlineComposer(locked, innerW, m.composer.Height())
		}
		parts = append(parts, m.mark("detail:composer", lipgloss.NewStyle().Width(innerW).Render(replyLabel+"\n"+compView)))
	}

	return m.theme.paneStyle(m.composing || m.detailFocus).
		Width(max(16, w-2)).
		Height(max(4, h-2)).
		Render(strings.Join(parts, "\n"))
}

// renderInlineComposer renders locked (already-sent) text highlighted in-place
// with the still-editable composer tail continuing right after it.
func (m *Model) renderInlineComposer(locked string, width, height int) string {
	width = max(8, width)
	height = max(1, height)

	var visualLines []string
	var lineOut strings.Builder
	var sentBuf strings.Builder
	var plainBuf strings.Builder
	col := 0
	lineHasContent := false

	flushSent := func() {
		if sentBuf.Len() > 0 {
			lineOut.WriteString(m.theme.sentInline.Render(sentBuf.String()))
			sentBuf.Reset()
		}
	}
	flushPlain := func() {
		if plainBuf.Len() > 0 {
			lineOut.WriteString(m.theme.itemNormal.Render(plainBuf.String()))
			plainBuf.Reset()
		}
	}
	commitLine := func() {
		flushSent()
		flushPlain()
		visualLines = append(visualLines, lineOut.String())
		lineOut.Reset()
		col = 0
		lineHasContent = false
	}

	for _, r := range locked {
		if r == '\n' {
			if !lineHasContent {
				// Highlight empty sent lines so sent blanks stay visible.
				sentBuf.WriteRune(' ')
			}
			commitLine()
			continue
		}
		txt := string(r)
		if r == '\t' {
			txt = "  "
		}
		rw := max(1, lipgloss.Width(txt))
		if col+rw > width && col > 0 {
			commitLine()
		}
		sentBuf.WriteString(txt)
		col += rw
		lineHasContent = true
	}
	flushSent()

	editable := m.composer.Value()
	curLine := m.composer.Line()
	li := m.composer.LineInfo()
	curCol := li.StartColumn + li.ColumnOffset
	cursorStyle := lipgloss.NewStyle().Reverse(true)
	cursorRow := max(0, len(visualLines))

	editLines := strings.Split(editable, "\n")
	for lineIdx, lineStr := range editLines {
		runes := []rune(lineStr)
		for runeIdx, r := range runes {
			txt := string(r)
			if r == '\t' {
				txt = "  "
			}
			rw := max(1, lipgloss.Width(txt))
			if col+rw > width && col > 0 {
				commitLine()
			}
			if m.composing && lineIdx == curLine && runeIdx == curCol {
				cursorRow = len(visualLines)
				flushPlain()
				lineOut.WriteString(cursorStyle.Render(txt))
			} else {
				plainBuf.WriteString(txt)
			}
			col += rw
			lineHasContent = true
		}
		if m.composing && lineIdx == curLine && curCol >= len(runes) {
			if col+1 > width && col > 0 {
				commitLine()
			}
			cursorRow = len(visualLines)
			flushPlain()
			lineOut.WriteString(cursorStyle.Render(" "))
			col++
			lineHasContent = true
		}
		if lineIdx < len(editLines)-1 {
			commitLine()
		}
	}
	commitLine()

	start := 0
	if cursorRow >= height {
		start = cursorRow - height + 1
	}
	end := min(len(visualLines), start+height)
	visible := append([]string(nil), visualLines[start:end]...)
	for len(visible) < height {
		visible = append(visible, "")
	}
	return strings.Join(visible, "\n")
}

func formatParamsLine(params map[string]any) string {
	keys := make([]string, 0, len(params))
	for k := range params {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		v := params[k]
		var valStr string
		switch tv := v.(type) {
		case map[string]any, []any:
			raw, err := json.Marshal(tv)
			if err == nil {
				valStr = string(raw)
			} else {
				valStr = fmt.Sprint(tv)
			}
		default:
			valStr = fmt.Sprint(v)
		}
		parts = append(parts, k+"="+valStr)
	}
	return "Params: " + strings.Join(parts, " · ")
}

func (m *Model) renderDetailContent(w int) string {
	m.lastMsgLine = 0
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
	if sum.Images > 0 {
		metaBadges = append(metaBadges, m.theme.keyHint.Render(fmt.Sprintf("[images: %d · v view · o open]", sum.Images)))
	}
	if len(metaBadges) > 0 {
		b.WriteString(strings.Join(metaBadges, "  ") + "\n\n")
	}
	if len(sum.Params) > 0 {
		b.WriteString(m.theme.muted.Render(wrapText(formatParamsLine(sum.Params), max(16, w-2))) + "\n\n")
	}

	for i, msg := range sum.Messages {
		if i == len(sum.Messages)-1 {
			m.lastMsgLine = strings.Count(b.String(), "\n")
		}
		badge := m.theme.roleBadge(msg.Role).Render(msg.Role)
		if msg.ToolCallID != "" {
			if fnName := callNames[msg.ToolCallID]; fnName != "" {
				badge += " " + m.theme.keyHint.Render("<- "+fnName)
			}
			badge += " " + m.theme.muted.Render("call="+msg.ToolCallID)
		}
		b.WriteString(badge + "\n")
		if msg.Text != "" {
			isSys := msg.Role == "system" || msg.Role == "developer"
			nlCount := strings.Count(msg.Text, "\n")
			if isSys && !m.expandSystem && (nlCount >= 6 || len(msg.Text) > 400) {
				firstLine := ""
				for _, line := range strings.Split(msg.Text, "\n") {
					if t := strings.TrimSpace(line); t != "" {
						firstLine = t
						break
					}
				}
				lineCount := nlCount + 1
				suffix := fmt.Sprintf("… (%d lines, %d chars — press s to expand)", lineCount, len(msg.Text))
				headW := max(10, w-2-lipgloss.Width(suffix))
				summary := truncate(firstLine, headW) + suffix
				b.WriteString(m.theme.muted.Render(summary) + "\n")
			} else {
				text := msg.Text
				if msg.Role == "tool" || msg.ToolCallID != "" {
					var buf bytes.Buffer
					if json.Indent(&buf, []byte(strings.TrimSpace(text)), "", "  ") == nil {
						text = buf.String()
					}
				}
				b.WriteString(wrapText(text, max(16, w-2)) + "\n")
			}
		}
		for idx, img := range msg.Images {
			tag := "[image]"
			if len(msg.Images) > 1 {
				tag = fmt.Sprintf("[image %d]", idx+1)
			}
			if strings.HasPrefix(img, "data:") {
				if preview, imgMeta, ok := RenderInlineImagePreview(img, min(64, max(16, w-6)), 14); ok {
					b.WriteString("  " + m.theme.muted.Render(fmt.Sprintf("%s %s (v zoom · o open)", tag, imgMeta)) + "\n")
					b.WriteString(preview + "\n")
					continue
				}
				b.WriteString("  " + m.theme.muted.Render(fmt.Sprintf("%s inline %d bytes (o open)", tag, len(img))) + "\n")
				continue
			}
			b.WriteString("  " + m.theme.muted.Render(fmt.Sprintf("%s %s (o open)", tag, truncate(img, max(16, w-20)))) + "\n")
		}
		for _, tc := range msg.ToolCalls {
			b.WriteString("  " + m.theme.keyHint.Render("-> "+tc.Name) + " " + tc.Arguments + "\n")
		}
		b.WriteString("\n")
	}

	if len(sum.Tools) > 0 {
		totalDescChars := 0
		names := make([]string, len(sum.Tools))
		for i, t := range sum.Tools {
			totalDescChars += len(t.Description)
			names[i] = t.Name
		}
		if !m.expandTools && (len(sum.Tools) > 3 || totalDescChars > 400) {
			b.WriteString(m.theme.sectionTitle.Render(fmt.Sprintf("Tools offered (%d)", len(sum.Tools))) +
				" " + m.theme.muted.Render("— press S to expand") + "\n")
			b.WriteString("  " + m.theme.keyHint.Render(wrapText(strings.Join(names, ", "), max(16, w-4))) + "\n\n")
		} else {
			b.WriteString(m.theme.sectionTitle.Render("Tools offered") + "\n")
			for _, t := range sum.Tools {
				b.WriteString("  • " + m.theme.keyHint.Render(t.Name) + "\n")
				if t.Description != "" {
					b.WriteString("    " + strings.ReplaceAll(wrapText(t.Description, max(16, w-6)), "\n", "\n    ") + "\n")
				}
			}
			b.WriteString("\n")
		}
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
	paneH := max(4, bodyH-2)
	lines := []string{
		m.theme.sectionTitle.Render(truncate(fmt.Sprintf("Templates (%d)", len(m.templates)), innerW)),
		"",
	}
	if len(m.templates) == 0 {
		lines = append(lines, m.theme.muted.Render(truncate("No templates saved yet. Press n to create one.", innerW)))
	} else {
		maxRows := max(1, paneH-len(lines))
		start, end := visibleWindow(len(m.templates), m.tplIdx, maxRows)
		for i := start; i < end; i++ {
			t := m.templates[i]
			bodyOneLine := strings.Join(strings.Fields(t.Body), " ")
			line := truncate(fmt.Sprintf("%-20s  %s", truncate(t.Name, 20), truncate(bodyOneLine, max(10, innerW-24))), innerW)
			var row string
			if i == m.tplIdx {
				row = m.theme.itemSelected.Width(innerW).Render(line)
			} else {
				row = m.theme.itemNormal.Width(innerW).Render(line)
			}
			lines = append(lines, m.mark(fmt.Sprintf("tpl:%d", i), row))
		}
	}
	return m.theme.paneFocused.Width(w).Height(paneH).Render(strings.Join(lines, "\n"))
}

func (m *Model) renderSettingsTab(bodyH int) string {
	w := max(30, m.width-2)
	innerW := max(20, w-2)
	paneH := max(4, bodyH-2)
	timeoutLabel := fmt.Sprintf("%ds", m.settings.RequestTimeoutS)
	if m.settings.RequestTimeoutS == 0 {
		timeoutLabel = "disabled (0s)"
	}
	themeLabel := m.settings.Theme
	if themeLabel == "" {
		themeLabel = "dark"
	}
	bellLabel := "off"
	if m.settings.Bell {
		bellLabel = "on"
	}
	rulesLine := fmt.Sprintf("  Rules (u pause, R):   %s", m.theme.muted.Render("none loaded (start with --rules <file>)"))
	if m.meta != nil && m.meta.RulesFile != "" {
		rulesStatus := "active"
		if m.settings.RulesPaused {
			rulesStatus = "paused"
		}
		rulesLine = fmt.Sprintf("  Rules (u pause, R):   %s (%s · %d auto)", m.theme.keyHint.Render(rulesStatus), truncate(m.meta.RulesFile, max(16, innerW-40)), m.meta.AutoRules)
	}

	lines := []string{
		m.theme.sectionTitle.Render(truncate("Stream & Queue Settings", innerW)),
		m.mark("set:mode", truncate(fmt.Sprintf("  Default mode (m):     %s  %s", m.theme.keyHint.Render(m.settings.StreamMode), m.theme.muted.Render("(word-chunk / char-chunk / once)")), innerW)),
		m.mark("set:delay", truncate(fmt.Sprintf("  Chunk delay (+/-, D): %d ms  %s", m.settings.ChunkDelayMS, m.theme.muted.Render("(presets: 0/150/300/500/1000)")), innerW)),
		m.mark("set:grace", truncate(fmt.Sprintf("  Char grace (g):       %d ms  %s", m.settings.CharGraceMS, m.theme.muted.Render("(presets: 0/150/250/350/500/1000)")), innerW)),
		m.mark("set:timeout", truncate(fmt.Sprintf("  Request timeout (t):  %s", m.theme.keyHint.Render(timeoutLabel)), innerW)),
		truncate(fmt.Sprintf("  Theme (p) / Bell (b): %s / %s", m.mark("set:theme", m.theme.keyHint.Render(themeLabel)), m.mark("set:bell", m.theme.keyHint.Render(bellLabel))), innerW),
		"",
		m.theme.sectionTitle.Render(truncate("API Authentication & Connect", innerW)),
		truncate(fmt.Sprintf("  API key (a):          %s  (%s · %s · %s)",
			m.mark("set:apikey", m.theme.keyHint.Render(m.displayAPIKey())),
			m.mark("set:key-vis", m.theme.muted.Render("v show/hide")),
			m.mark("set:key-copy", m.theme.muted.Render("Y copy")),
			m.mark("set:snippet", m.theme.muted.Render("c snippet")),
		), innerW),
		m.mark("set:rules", truncate(rulesLine, innerW)),
		"",
		m.theme.sectionTitle.Render(truncate(fmt.Sprintf("Models (%d)", len(m.models)), innerW)),
	}
	maxModelRows := max(1, paneH-len(lines))
	start, end := visibleWindow(len(m.models), m.settingsIdx, maxModelRows)
	for i := start; i < end; i++ {
		mod := m.models[i]
		var tags []string
		if mod.SupportsVision || (mod.Capabilities != nil && mod.Capabilities.Vision) {
			tags = append(tags, "[vision]")
		}
		if mod.Capabilities == nil || mod.Capabilities.ToolUse {
			tags = append(tags, "[tools]")
		}
		if mod.MaxModelLen > 0 {
			tags = append(tags, "["+formatContextLen(mod.MaxModelLen)+"]")
		}
		capStr := strings.Join(tags, " ")
		descOneLine := strings.Join(strings.Fields(mod.Description), " ")
		meta := capStr
		if descOneLine != "" {
			if meta != "" {
				meta += "  "
			}
			meta += descOneLine
		}
		line := truncate(fmt.Sprintf("%-22s  %-8s  %s", truncate(mod.ID, 22), truncate(mod.OwnedBy, 8), meta), innerW)
		var row string
		if i == m.settingsIdx {
			row = m.theme.itemSelected.Width(innerW).Render(line)
		} else {
			row = m.theme.itemNormal.Width(innerW).Render(line)
		}
		lines = append(lines, m.mark(fmt.Sprintf("model:%d", i), row))
	}
	return m.theme.paneFocused.Width(w).Height(paneH).Render(strings.Join(lines, "\n"))
}

func formatContextLen(n int) string {
	if n >= 1000 && n%1000 == 0 {
		return fmt.Sprintf("%dk", n/1000)
	}
	return fmt.Sprintf("%d", n)
}

func (m *Model) renderHelpModal() string {
	maxW := max(40, m.width-8)
	rawLines := []string{
		"HumanGPT TUI Help",
		"",
		"Tabs:          1 Queue · 2 History · 3 Templates · 4 Settings",
		"Queue:         j/k move · Tab scroll · Enter reply · m mode · z size · t tool · e err · s/S · d/x",
		"Scroll pane:   j/k/↑/↓ line · PgUp/PgDn/Ctrl+U/D page · g/G top/end · s/S fold · Tab/Esc back",
		"Replying:      Ctrl+S/Alt+Enter send · Ctrl+E editor · Alt+z size · Ctrl+T tpl · Ctrl+G JSON",
		"Tool modal:    Enter form · Tab scroll desc · g gen · Ctrl+J raw · Ctrl+E editor",
		"History:       j/k move · Tab scroll · s/S fold · v image · E export · f resend · y copy · R",
		"Templates:     n new · e edit · d delete (confirms)",
		"Settings:      m mode · +/-/D delay · g grace · t timeout · p theme · b bell · a/v/Y key · u/R",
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
		var row string
		if i == m.tplPickIdx {
			row = m.theme.itemSelected.Render(line)
		} else {
			row = m.theme.itemNormal.Render(line)
		}
		lines = append(lines, m.mark(fmt.Sprintf("tplpick:%d", i), row))
	}
	lines = append(lines, "", m.theme.muted.Render("Enter insert · Esc cancel"))
	return m.theme.modalBox.Render(strings.Join(lines, "\n"))
}

func (m *Model) renderTemplateEditorModal() string {
	modalW := min(76, max(44, m.width-8))
	lines := []string{
		m.theme.sectionTitle.Render("Edit Template"),
		"",
		m.mark("tpledit:name", m.tplNameInput.View()),
		"",
		m.mark("tpledit:body", m.tplBodyInput.View()),
		"",
		m.theme.muted.Render("Tab switch field · Ctrl+S save · Esc cancel"),
	}
	return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
}

func (m *Model) renderToggleRow(label string, val, focused bool) string {
	box := "[ ]"
	if val {
		box = "[x]"
	}
	text := fmt.Sprintf("%-9s%s", label+":", box)
	if focused {
		return m.theme.itemSelected.Render(text)
	}
	return m.theme.itemNormal.Render(text)
}

func (m *Model) renderModelEditorModal() string {
	modalW := min(72, max(44, m.width-8))
	title := "Edit Model"
	if m.modelAdding {
		title = "Add Model"
	}
	innerW := max(20, modalW-6)
	lines := []string{
		m.theme.sectionTitle.Render(title),
		"",
		m.mark("modedit:id", m.modelIDInput.View()),
		m.mark("modedit:desc", m.modelDescInput.View()),
		m.mark("modedit:price", m.modelPriceInput.View()),
		m.mark("modedit:ctx", m.modelCtxInput.View()),
		m.mark("modedit:vision", m.renderToggleRow("Vision", m.modelVision, m.modelFieldIdx == 4)),
		m.mark("modedit:tools", m.renderToggleRow("Tools", m.modelToolUse, m.modelFieldIdx == 5)),
		"",
		m.theme.muted.Render(truncate("Tab field · Space toggle · Enter/Ctrl+S save · Esc cancel", innerW)),
	}
	return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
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
	return m.buildQuickSnippetsForOS(runtime.GOOS)
}

func (m *Model) buildQuickSnippetsForOS(goos string) (py, curlCmd string) {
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
	if goos == "windows" {
		payload := fmt.Sprintf(`{"model":%q,"messages":[{"role":"user","content":"Hello!"}]}`, model)
		escapedPayload := strings.ReplaceAll(payload, `"`, `\"`)
		escapedKey := strings.ReplaceAll(key, `"`, `\"`)
		curlCmd = fmt.Sprintf(
			`curl.exe %s/chat/completions -H "Content-Type: application/json" -H "Authorization: Bearer %s" -d "%s"`,
			base, escapedKey, escapedPayload,
		)
	} else {
		curlCmd = fmt.Sprintf(
			"curl %s/chat/completions \\\n  -H 'Content-Type: application/json' \\\n  -H 'Authorization: Bearer %s' \\\n  -d '{\"model\":%q,\"messages\":[{\"role\":\"user\",\"content\":\"Hello!\"}]}'",
			base, key, model,
		)
	}
	return py, curlCmd
}

func (m *Model) renderSnippetModal() string {
	modalW := min(80, max(50, m.width-6))
	py, curlCmd := m.buildQuickSnippets()
	innerW := modalW - 6
	pyBlock := lipgloss.NewStyle().Width(innerW).Render(
		m.theme.keyHint.Render("[1 / y] Python (openai SDK):") + "\n" + truncate(strings.ReplaceAll(py, "\n", "  "), innerW),
	)
	curlBlock := lipgloss.NewStyle().Width(innerW).Render(
		m.theme.keyHint.Render("[2] curl:") + "\n" + wrapText(curlCmd, innerW),
	)
	lines := []string{
		m.theme.sectionTitle.Render("Quick Connect Snippets"),
		m.mark("snippet:py", pyBlock),
		m.mark("snippet:curl", curlBlock),
		m.theme.muted.Render("1 / y copy Python · 2 copy curl · Esc close"),
	}
	return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
}

func (m *Model) renderExportModal() string {
	lines := []string{
		m.theme.sectionTitle.Render("Export Answered Request"),
		m.theme.muted.Render("Target: " + shortID(m.detail.Request.ID)),
		"",
		m.mark("export:1", m.theme.itemNormal.Render("[1 / y] Copy YAML auto rule to clipboard")),
		m.mark("export:2", m.theme.itemNormal.Render("[2]     Append YAML rule to "+m.exportRulePath())),
		m.mark("export:3", m.theme.itemNormal.Render("[3]     Save replay fixture to "+m.exportFixtureDir())),
		"",
		m.theme.muted.Render("1-3 / y export · Esc cancel"),
	}
	return m.theme.modalBox.Width(min(64, max(44, m.width-8))).Render(strings.Join(lines, "\n"))
}

func (m *Model) renderImageViewerModal() string {
	imgs := allRequestImages(m.detail)
	modalW := min(max(44, m.width-6), 116)
	innerW := max(20, modalW-6)
	maxPreviewH := max(3, m.height-13)

	if len(imgs) == 0 {
		lines := []string{
			m.theme.sectionTitle.Render("Image Viewer"),
			"",
			m.theme.muted.Render("No images in this request."),
			"",
			m.theme.muted.Render("v / Esc close"),
		}
		return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
	}

	idx := clampIdx(m.imageViewerIdx, len(imgs))
	img := imgs[idx]
	title := fmt.Sprintf("Image %d/%d (msg #%d %s)", idx+1, len(imgs), img.MsgIdx, img.Role)
	var metaLine string
	var bodyBlock string
	if strings.HasPrefix(img.URL, "data:") {
		if preview, imgMeta, ok := RenderInlineImagePreview(img.URL, max(12, innerW-2), maxPreviewH); ok {
			metaLine = m.theme.muted.Render(truncate(imgMeta, innerW))
			bodyBlock = preview
		} else if ext, raw, err := ParseDataURI(img.URL); err == nil {
			metaLine = m.theme.muted.Render(truncate(fmt.Sprintf("%s · %d bytes (press o to open)", ext, len(raw)), innerW))
			bodyBlock = m.theme.muted.Render("Preview unavailable for this image encoding.")
		} else {
			metaLine = m.theme.muted.Render(truncate(fmt.Sprintf("inline URI (%d bytes)", len(img.URL)), innerW))
			bodyBlock = m.theme.muted.Render("Could not decode inline image.")
		}
	} else {
		metaLine = m.theme.muted.Render(truncate(img.URL, innerW))
		bodyBlock = m.theme.muted.Render("Remote URL (not fetched by server). Press o to open in external viewer.")
	}

	lines := []string{
		m.theme.sectionTitle.Render(truncate(title, innerW)),
		metaLine,
		"",
		bodyBlock,
		"",
		truncate(
			m.mark("img:prev", m.theme.muted.Render("←"))+"/"+
				m.mark("img:next", m.theme.muted.Render("→"))+" "+
				m.theme.muted.Render("switch")+" · "+
				m.mark("img:open", m.theme.muted.Render("o open external"))+" · "+
				m.mark("img:close", m.theme.muted.Render("v / Esc close")),
			innerW,
		),
	}
	return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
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
		header := msg.Role
		if msg.ToolCallID != "" {
			header += " call=" + msg.ToolCallID
		}
		fmt.Fprintf(&b, "[%s]\n", header)
		if msg.Text != "" {
			b.WriteString(msg.Text + "\n")
		}
		for _, img := range msg.Images {
			if strings.HasPrefix(img, "data:") {
				fmt.Fprintf(&b, "[image: inline data URI (%d bytes)]\n", len(img))
			} else {
				fmt.Fprintf(&b, "[image: %s]\n", img)
			}
		}
		for _, tc := range msg.ToolCalls {
			if tc.ID != "" {
				fmt.Fprintf(&b, "-> %s(%s) [id=%s]\n", tc.Name, tc.Arguments, tc.ID)
			} else {
				fmt.Fprintf(&b, "-> %s(%s)\n", tc.Name, tc.Arguments)
			}
		}
		b.WriteString("\n")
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

func truncate(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	var out strings.Builder
	curW := 0
	limit := maxWidth - 1
	hasANSI := false
	for i := 0; i < len(s); {
		if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '[' {
			hasANSI = true
			j := i + 2
			for j < len(s) && !(s[j] >= '@' && s[j] <= '~') {
				j++
			}
			if j < len(s) {
				j++
			}
			out.WriteString(s[i:j])
			i = j
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		rw := lipgloss.Width(string(r))
		if curW+rw > limit {
			break
		}
		out.WriteRune(r)
		curW += rw
		i += size
	}
	out.WriteString("…")
	if hasANSI {
		out.WriteString("\x1b[0m")
	}
	return out.String()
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
		runes := []rune(para)
		start := 0
		for start < len(runes) {
			col := 0
			lastSpace := -1
			end := start
			for end < len(runes) {
				rw := lipgloss.Width(string(runes[end]))
				if col+rw > width && end > start {
					break
				}
				if runes[end] == ' ' {
					lastSpace = end
				}
				col += rw
				end++
			}
			if end == len(runes) {
				out = append(out, string(runes[start:end]))
				break
			}
			if lastSpace > start {
				line := strings.TrimRight(string(runes[start:lastSpace]), " ")
				out = append(out, line)
				start = lastSpace + 1
				for start < len(runes) && runes[start] == ' ' {
					start++
				}
			} else {
				out = append(out, string(runes[start:end]))
				start = end
			}
		}
	}
	return strings.Join(out, "\n")
}

func (m *Model) renderConfirmModal() string {
	modalW := min(64, max(40, m.width-8))
	innerW := max(20, modalW-6)
	yesLabel := "y / Enter Confirm"
	if m.confirm.confirmKey != "" && m.confirm.confirmKey != "y" {
		yesLabel = fmt.Sprintf("y / %s / Enter Confirm", m.confirm.confirmKey)
	}
	yesBtn := m.mark("confirm:yes", m.theme.keyHint.Render("["+yesLabel+"]"))
	noBtn := m.mark("confirm:no", m.theme.muted.Render("[n / Esc Cancel]"))
	lines := []string{
		m.theme.sectionTitle.Render(truncate(m.confirm.title, innerW)),
		"",
		wrapText(m.confirm.detail, innerW),
		"",
		yesBtn + "   " + noBtn,
	}
	return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
}

func (m *Model) renderReasoningModal() string {
	modalW := min(76, max(44, m.width-8))
	innerW := max(20, modalW-6)
	title := "Reasoning / Thinking Trace"
	if m.reasoningReqID != "" {
		title += " (" + shortID(m.reasoningReqID) + ")"
	}
	lines := []string{
		m.theme.sectionTitle.Render(truncate(title, innerW)),
		m.theme.muted.Render(truncate("Optional reasoning_content (Chat) or reasoning summary (Responses). Leave empty to clear.", innerW)),
		"",
		m.reasoningInput.View(),
		"",
		m.theme.muted.Render(truncate("Ctrl+S save draft · Esc cancel", innerW)),
	}
	return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
}

func (m *Model) formatTimeoutRemaining(createdAt float64) (label string, warn, ok bool) {
	if m.settings.RequestTimeoutS <= 0 || createdAt <= 0 {
		return "", false, false
	}
	elapsed := m.now().Sub(time.Unix(0, int64(createdAt*1e9)))
	if elapsed < 0 {
		elapsed = 0
	}
	rem := time.Duration(m.settings.RequestTimeoutS)*time.Second - elapsed
	if rem <= 0 {
		return "expired", true, true
	}
	warn = rem <= 30*time.Second
	switch {
	case rem < time.Minute:
		return fmt.Sprintf("%ds left", int(rem.Seconds())), warn, true
	case rem < time.Hour:
		return fmt.Sprintf("%dm left", int(rem.Minutes())), warn, true
	default:
		return fmt.Sprintf("%dh left", int(rem.Hours())), warn, true
	}
}

func formatAge(createdAt float64) string {
	return formatAgeAt(createdAt, time.Now())
}

func formatAgeAt(createdAt float64, now time.Time) string {
	if createdAt <= 0 {
		return "0s"
	}
	d := now.Sub(time.Unix(0, int64(createdAt*1e9)))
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
