package tui

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/schema"
)

func (m *Model) handleDetailScrollKey(msg tea.KeyMsg) bool {
	switch msg.String() {
	case "j", "down":
		m.viewport.LineDown(1)
	case "k", "up":
		m.viewport.LineUp(1)
	case "ctrl+d", "pgdown", " ":
		m.viewport.HalfViewDown()
	case "ctrl+u", "pgup":
		m.viewport.HalfViewUp()
	case "g", "home":
		m.viewport.GotoTop()
	case "G", "end":
		m.viewport.GotoBottom()
	case "s":
		m.expandSystem = !m.expandSystem
		m.clearSelection()
		m.refreshViewport()
	case "S":
		m.expandTools = !m.expandTools
		m.clearSelection()
		m.refreshViewport()
	case "tab", "esc", "h", "left":
		m.detailFocus = false
	default:
		return false
	}
	return true
}

func (m *Model) handleQueueKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.detailFocus && m.handleDetailScrollKey(msg) {
		return m, nil
	}
	switch msg.String() {
	case "tab", "l", "right":
		if m.selectedItem() != nil {
			m.detailFocus = true
		}
		return m, nil
	case "j", "down":
		if len(m.pending) > 0 && m.pendingIdx < len(m.pending)-1 {
			m.pendingIdx++
			return m, m.ensureSelectedDetail()
		}
	case "k", "up":
		if m.pendingIdx > 0 {
			m.pendingIdx--
			return m, m.ensureSelectedDetail()
		}
	case "enter", "i":
		sel := m.selectedItem()
		if sel == nil {
			return m, nil
		}
		m.detailFocus = false
		m.composing = true
		m.composer.Focus()
		m.syncComposerToSelected()
		return m, tea.Batch(m.claimCmd(sel.ID), textarea.Blink)
	case "T":
		if m.selectedItem() == nil {
			return m, nil
		}
		if len(m.templates) == 0 {
			return m, m.setToast("No templates yet (press 3 to create one)", true)
		}
		m.modal = modalTplPicker
		m.tplPickIdx = clampIdx(m.tplPickIdx, len(m.templates))
	case "t":
		return m, m.openToolModal()
	case "e":
		return m, m.openErrorModal()
	case "m":
		return m, m.cycleStreamMode()
	case "a":
		return m, m.acceptSuggestion()
	case "G":
		return m, m.generateResponseSkeleton()
	case "r":
		m.clearSelection()
		m.showRaw = !m.showRaw
		m.refreshViewport()
	case "R":
		return m, m.openReasoningModal()
	case "s":
		m.expandSystem = !m.expandSystem
		m.clearSelection()
		m.refreshViewport()
	case "S":
		m.expandTools = !m.expandTools
		m.clearSelection()
		m.refreshViewport()
	case "z":
		m.toggleComposerExpanded()
	case "y":
		return m, m.copyDetailCmd()
	case "v":
		return m, m.openImageViewer()
	case "o":
		return m, m.openImageCmd()
	case "c":
		if sel := m.selectedItem(); sel != nil {
			return m, m.claimCmd(sel.ID)
		}
	case "d":
		if sel := m.selectedItem(); sel != nil {
			id := sel.ID
			m.openConfirm("Discard Request?", shortID(id)+" — Returns 503 to the waiting client.", "d", func() tea.Cmd {
				return m.discardCmd(id)
			})
		}
	case "x":
		if sel := m.selectedItem(); sel != nil {
			id := sel.ID
			m.openConfirm("Force Timeout?", shortID(id)+" — Returns 504 to the waiting client.", "x", func() tea.Cmd {
				return m.timeoutCmd(id)
			})
		}
	case "D":
		if len(m.pending) > 0 {
			n := len(m.pending)
			m.openConfirm("Discard All Pending?", fmt.Sprintf("Discard all %d pending requests (returns 503 to waiting clients).", n), "D", func() tea.Cmd {
				return m.discardAllCmd()
			})
		}
	case "/":
		m.filtering = true
		m.filterInput.SetValue(m.pendingFilter)
		m.filterInput.Focus()
		return m, textinput.Blink
	case "esc":
		if m.pendingFilter != "" {
			m.pendingFilter = ""
			return m, m.loadRequests(false)
		}
	case "J":
		m.viewport.LineDown(3)
	case "K":
		m.viewport.LineUp(3)
	case "pgdown", "ctrl+d":
		m.viewport.HalfViewDown()
	case "pgup", "ctrl+u":
		m.viewport.HalfViewUp()
	}
	return m, nil
}

func nextHistoryStatus(cur string) string {
	order := []string{"", "answered", "streamed", "errored", "discarded", "timed_out", "interrupted"}
	for i, s := range order {
		if s == cur {
			return order[(i+1)%len(order)]
		}
	}
	return ""
}

func (m *Model) handleHistoryKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.detailFocus && m.handleDetailScrollKey(msg) {
		return m, nil
	}
	switch msg.String() {
	case "tab", "l", "right":
		if m.selectedItem() != nil {
			m.detailFocus = true
		}
		return m, nil
	case "j", "down":
		if len(m.history) > 0 && m.historyIdx < len(m.history)-1 {
			m.historyIdx++
			return m, m.ensureSelectedDetail()
		}
	case "k", "up":
		if m.historyIdx > 0 {
			m.historyIdx--
			return m, m.ensureSelectedDetail()
		}
	case "r":
		m.clearSelection()
		m.showRaw = !m.showRaw
		m.refreshViewport()
	case "s":
		m.expandSystem = !m.expandSystem
		m.clearSelection()
		m.refreshViewport()
	case "S":
		m.expandTools = !m.expandTools
		m.clearSelection()
		m.refreshViewport()
	case "F":
		m.historyStatus = nextHistoryStatus(m.historyStatus)
		m.historyIdx = 0
		label := "all"
		if m.historyStatus != "" {
			label = m.historyStatus
		}
		return m, tea.Batch(m.loadRequests(true), m.setToast("History filter: "+label, false))
	case "L":
		if m.historyLimit <= 0 {
			m.historyLimit = 200
		}
		m.historyLimit += 200
		return m, tea.Batch(m.loadRequests(true), m.setToast(fmt.Sprintf("History limit: %d", m.historyLimit), false))
	case "C":
		m.openConfirm("Clear History?", "Delete all finished requests and stored responses.", "C", func() tea.Cmd {
			return m.clearHistoryCmd()
		})
	case "y":
		return m, m.copyDetailCmd()
	case "v":
		return m, m.openImageViewer()
	case "o":
		return m, m.openImageCmd()
	case "E":
		return m, m.openExportModal()
	case "f":
		return m, m.resendSelectedCmd()
	case "R":
		if sel := m.selectedItem(); sel != nil {
			id := sel.ID
			m.openConfirm("Requeue Request?", shortID(id)+" — Deletes saved response and returns request to pending.", "R", func() tea.Cmd {
				return m.requeueCmd(id)
			})
		}
	case "/":
		m.filtering = true
		m.filterInput.SetValue(m.historyFilter)
		m.filterInput.Focus()
		return m, textinput.Blink
	case "esc":
		if m.historyFilter != "" {
			m.historyFilter = ""
			return m, m.loadRequests(true)
		}
	case "J":
		m.viewport.LineDown(3)
	case "K":
		m.viewport.LineUp(3)
	case "pgdown", "ctrl+d":
		m.viewport.HalfViewDown()
	case "pgup", "ctrl+u":
		m.viewport.HalfViewUp()
	}
	return m, nil
}

func (m *Model) handleFilterKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.filtering = false
		m.filterInput.Blur()
		if m.activeTab == tabQueue {
			m.pendingFilter = ""
			return m, m.loadRequests(false)
		}
		m.historyFilter = ""
		return m, m.loadRequests(true)
	case tea.KeyEnter:
		m.filtering = false
		m.filterInput.Blur()
		val := strings.TrimSpace(m.filterInput.Value())
		if m.activeTab == tabQueue {
			m.pendingFilter = val
			return m, m.loadRequests(false)
		}
		m.historyFilter = val
		return m, m.loadRequests(true)
	}
	var cmd tea.Cmd
	m.filterInput, cmd = m.filterInput.Update(msg)
	return m, cmd
}

func (m *Model) toggleComposerExpanded() {
	m.composerExpanded = !m.composerExpanded
	m.resize()
}

func (m *Model) openComposerExternalEditor() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil {
		return nil
	}
	bin, editorArgs, err := resolveEditor(editorGOOS, os.Getenv, editorLookPath)
	if err != nil {
		return m.setToast(err.Error(), true)
	}
	tmp, err := os.CreateTemp("", "humangpt-reply-*.txt")
	if err != nil {
		return m.setToast(err.Error(), true)
	}
	path := tmp.Name()
	if _, err := tmp.WriteString(m.composer.Value()); err != nil {
		tmp.Close()
		_ = os.Remove(path)
		return m.setToast(err.Error(), true)
	}
	tmp.Close()

	reqID := sel.ID
	cmd := exec.Command(bin, append(editorArgs, path)...)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return editorFinishedMsg{target: "composer", requestID: reqID, path: path, err: err}
	})
}

func (m *Model) handleComposerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if msg.Type == tea.KeyEsc {
		if sel := m.selectedItem(); sel != nil {
			m.drafts[sel.ID] = m.composer.Value()
		}
		m.composing = false
		m.composer.Blur()
		return m, nil
	}
	if msg.Type == tea.KeyCtrlS || (msg.Type == tea.KeyEnter && msg.Alt) {
		return m, m.submitComposer()
	}
	if msg.Type == tea.KeyCtrlT {
		if len(m.templates) == 0 {
			return m, m.setToast("No templates yet (press 3 to create one)", true)
		}
		m.modal = modalTplPicker
		m.tplPickIdx = clampIdx(m.tplPickIdx, len(m.templates))
		return m, nil
	}
	if msg.Type == tea.KeyCtrlG {
		return m, m.generateResponseSkeleton()
	}
	if msg.Type == tea.KeyCtrlE {
		return m, m.openComposerExternalEditor()
	}
	if msg.Type == tea.KeyCtrlR {
		return m, m.openReasoningModal()
	}
	if msg.Alt && msg.String() == "alt+z" {
		m.toggleComposerExpanded()
		return m, nil
	}

	var cmd tea.Cmd
	m.composer, cmd = m.composer.Update(msg)

	sel := m.selectedItem()
	if sel == nil {
		return m, cmd
	}
	val := m.composer.Value()
	if m.isLiveWordChunk(sel) {
		deltas, tail := LockWords(val)
		if len(deltas) > 0 {
			m.composer.SetValue(tail)
			m.composer.CursorEnd()
			for _, d := range deltas {
				m.locked[sel.ID] += d
				m.deltaQueue = append(m.deltaQueue, deltaWork{requestID: sel.ID, text: d})
			}
			m.drafts[sel.ID] = tail
			return m, tea.Batch(cmd, m.flushDeltaQueue())
		}
	} else if m.isLiveCharChunk(sel) {
		return m, tea.Batch(cmd, m.syncAndFlushCharChunk(sel.ID, val))
	}
	m.drafts[sel.ID] = val
	return m, cmd
}

func (m *Model) effectiveStreamMode(item *client.RequestItem) string {
	if item == nil {
		return ""
	}
	if ov, ok := m.modeOverrides[item.ID]; ok && openai.ValidMode(ov) {
		return ov
	}
	return item.StreamMode
}

func (m *Model) isLiveWordChunk(item *client.RequestItem) bool {
	return item != nil && item.Stream && m.effectiveStreamMode(item) == openai.ModeWordChunk
}

func (m *Model) isLiveCharChunk(item *client.RequestItem) bool {
	return item != nil && item.Stream && m.effectiveStreamMode(item) == openai.ModeCharChunk
}

func (m *Model) syncAndFlushCharChunk(id, val string) tea.Cmd {
	buf := m.charBufs[id]
	if buf == nil {
		buf = &CharBuffer{}
		m.charBufs[id] = buf
	}
	buf.Sync(val, m.now())
	return m.flushCharBuffer(id)
}

func (m *Model) flushCharBuffer(id string) tea.Cmd {
	buf := m.charBufs[id]
	if buf == nil {
		return nil
	}
	delay := time.Duration(m.settings.CharGraceMS) * time.Millisecond
	locked, rem, nextDue := buf.Flush(m.now(), delay)
	var cmds []tea.Cmd
	if locked != "" {
		m.locked[id] += locked
		m.deltaQueue = append(m.deltaQueue, deltaWork{requestID: id, text: locked})
		m.drafts[id] = rem
		if sel := m.selectedItem(); sel != nil && sel.ID == id {
			m.composer.SetValue(rem)
			m.composer.CursorEnd()
		}
		if cmd := m.flushDeltaQueue(); cmd != nil {
			cmds = append(cmds, cmd)
		}
	} else {
		m.drafts[id] = buf.Remaining()
	}
	if nextDue > 0 {
		m.charSeq[id]++
		seq := m.charSeq[id]
		cmds = append(cmds, tea.Tick(nextDue, func(time.Time) tea.Msg {
			return charFlushMsg{requestID: id, seq: seq}
		}))
	}
	return tea.Batch(cmds...)
}

func (m *Model) selectedItem() *client.RequestItem {
	if m.activeTab == tabHistory {
		if m.historyIdx >= 0 && m.historyIdx < len(m.history) {
			return &m.history[m.historyIdx]
		}
		return nil
	}
	if m.activeTab == tabQueue {
		if m.pendingIdx >= 0 && m.pendingIdx < len(m.pending) {
			return &m.pending[m.pendingIdx]
		}
	}
	return nil
}

func (m *Model) ensureSelectedDetail() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil {
		m.clearSelection()
		m.detail = nil
		m.detailID = ""
		m.refreshViewport()
		return nil
	}
	if m.detailID == sel.ID && m.detail != nil {
		return nil
	}
	m.syncComposerToSelected()
	return m.loadDetail(sel.ID)
}

func (m *Model) syncComposerToSelected() {
	sel := m.selectedItem()
	if sel == nil {
		m.composer.SetValue("")
		return
	}
	draft := m.drafts[sel.ID]
	if m.composer.Value() != draft {
		m.composer.SetValue(draft)
		m.composer.CursorEnd()
	}
}

func (m *Model) flushDeltaQueue() tea.Cmd {
	if m.deltaInFlight || len(m.deltaQueue) == 0 {
		return nil
	}
	work := m.deltaQueue[0]
	m.deltaQueue = m.deltaQueue[1:]
	m.deltaInFlight = true
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		return deltaDoneMsg{requestID: work.requestID, err: c.Delta(ctx, work.requestID, work.text)}
	}
}

func (m *Model) dropQueuedFor(requestID string) {
	kept := m.deltaQueue[:0]
	for _, w := range m.deltaQueue {
		if w.requestID != requestID {
			kept = append(kept, w)
		}
	}
	m.deltaQueue = kept
	delete(m.charBufs, requestID)
	m.charSeq[requestID]++
	if m.pendingSubmit != nil && m.pendingSubmit.requestID == requestID {
		m.pendingSubmit = nil
		m.submitting = false
	}
}

func (m *Model) generateResponseSkeleton() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil {
		return nil
	}
	if m.detail == nil || m.detail.Request.ID != sel.ID {
		return m.setToast("Loading request...", false)
	}
	rf := openai.ParseResponseFormat(m.detail.Summary.ResponseFormat)
	if rf.Kind == "" {
		return m.setToast("Request has no response_format schema", true)
	}
	skel := "{\n  \n}"
	if rf.Kind == "json_schema" {
		gen, err := schema.GenerateJSON(rf.Schema, true)
		if err != nil {
			return m.setToast(err.Error(), true)
		}
		skel = gen
	}
	m.drafts[sel.ID] = skel
	m.composing = true
	m.composer.Focus()
	m.composer.SetValue(skel)
	m.composer.CursorEnd()
	return tea.Batch(textarea.Blink, m.setToast("Generated JSON skeleton", false))
}

func (m *Model) submitComposer() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil || m.submitting {
		return nil
	}
	tail := m.composer.Value()
	text := m.locked[sel.ID] + tail
	if m.isLiveWordChunk(sel) {
		text = m.locked[sel.ID] + FinishTail(tail)
	} else if m.isLiveCharChunk(sel) {
		text = m.locked[sel.ID] + tail
		delete(m.charBufs, sel.ID)
		m.charSeq[sel.ID]++
	}

	staged := m.stagedCalls[sel.ID]
	if m.detail != nil && m.detail.Request.ID == sel.ID {
		choice := openai.ParseToolChoice(m.detail.Summary.ToolChoice)
		if len(staged) == 0 {
			if choice.Mode == openai.ToolChoiceRequired || choice.Mode == openai.ToolChoiceSpecific {
				return m.setToast("Tool call required (press t to add one)", true)
			}
			rf := openai.ParseResponseFormat(m.detail.Summary.ResponseFormat)
			if rf.Kind == "json_object" && !json.Valid([]byte(strings.TrimSpace(text))) {
				return m.setToast("Response must be valid JSON (response_format: json_object)", true)
			}
			if rf.Kind == "json_schema" {
				if errs := schema.Validate(rf.Schema, text); len(errs) > 0 {
					return m.setToast("Schema error: "+errs[0], true)
				}
			}
		} else if choice.Mode == openai.ToolChoiceSpecific {
			matched := false
			for _, c := range staged {
				if c.Name == choice.ForcedTool {
					matched = true
					break
				}
			}
			if !matched {
				return m.setToast("tool_choice requires "+choice.ForcedTool, true)
			}
		}
	}

	mode := m.effectiveStreamMode(sel)
	reasoning := strings.TrimSpace(m.reasoningDrafts[sel.ID])
	m.submitting = true
	m.composing = false
	m.composer.Blur()

	if m.deltaInFlight || len(m.deltaQueue) > 0 {
		m.pendingSubmit = &submitWork{
			requestID:  sel.ID,
			text:       text,
			reasoning:  reasoning,
			toolCalls:  append([]openai.ToolCall(nil), staged...),
			streamMode: mode,
		}
		return nil
	}
	return m.sendAnswer(sel.ID, text, reasoning, staged, mode)
}

func (m *Model) sendAnswer(id, text, reasoning string, calls []openai.ToolCall, streamMode string) tea.Cmd {
	inputs := make([]client.ToolCallInput, 0, len(calls))
	for _, tc := range calls {
		inputs = append(inputs, client.ToolCallInput{
			ID:        tc.ID,
			Name:      tc.Name,
			Arguments: json.RawMessage(tc.Arguments),
		})
	}
	return m.sendAnswerInput(id, client.AnswerInput{
		Text:       text,
		Reasoning:  reasoning,
		ToolCalls:  inputs,
		StreamMode: streamMode,
	}, fmt.Sprintf("Answered %s", shortID(id)))
}

func (m *Model) sendAnswerInput(id string, in client.AnswerInput, toast string) tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		err := c.Answer(ctx, id, in)
		return actionDoneMsg{toast: toast, err: err, refresh: true, clearID: id}
	}
}

func (m *Model) injectErrorCmd(id string, in client.ErrorInput, toast string) tea.Cmd {
	c, base := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := opContext(base)
		defer cancel()
		err := c.InjectError(ctx, id, in)
		return actionDoneMsg{toast: toast, err: err, refresh: true, clearID: id}
	}
}

func (m *Model) acceptSuggestion() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil {
		return nil
	}
	if m.detail == nil || m.detail.Request.ID != sel.ID {
		return m.setToast("Loading request...", false)
	}
	sug := m.detail.Suggestion
	if sug == nil {
		return m.setToast("No rule suggestion for this request", true)
	}
	if sug.Error != nil {
		m.dropQueuedFor(sel.ID)
		return m.injectErrorCmd(sel.ID, *sug.Error, fmt.Sprintf("Injected %s", sug.RuleName))
	}
	if sug.Refusal != "" || sug.FinishReason == openai.FinishLength || sug.FinishReason == openai.FinishContentFilter {
		m.dropQueuedFor(sel.ID)
		return m.sendAnswerInput(sel.ID, client.AnswerInput{
			Text:         sug.Text,
			Reasoning:    sug.Reasoning,
			Refusal:      sug.Refusal,
			FinishReason: sug.FinishReason,
		}, fmt.Sprintf("Sent rule %s to %s", sug.RuleName, shortID(sel.ID)))
	}
	if len(sug.ToolCalls) > 0 {
		m.stagedCalls[sel.ID] = append([]openai.ToolCall(nil), sug.ToolCalls...)
	}
	if sug.Reasoning != "" {
		m.reasoningDrafts[sel.ID] = sug.Reasoning
	}
	m.drafts[sel.ID] = sug.Text
	m.syncComposerToSelected()
	m.refreshViewport()
	m.composing = true
	m.composer.Focus()
	return tea.Batch(
		m.claimCmd(sel.ID),
		textarea.Blink,
		m.setToast(fmt.Sprintf("Loaded rule %q (Ctrl+S to send)", sug.RuleName), false),
	)
}

func (m *Model) copyDetailCmd() tea.Cmd {
	if m.detail == nil {
		return m.setToast("Loading request...", false)
	}
	text := copyRequestDetailText(m.detail, m.showRaw)
	if err := copyClipboard(text); err != nil {
		return m.setToast(err.Error(), true)
	}
	return m.setToast("Copied to clipboard", false)
}

type requestImage struct {
	Role   string
	MsgIdx int
	URL    string
}

func allRequestImages(d *client.RequestDetail) []requestImage {
	if d == nil {
		return nil
	}
	var out []requestImage
	for i, msg := range d.Summary.Messages {
		for _, img := range msg.Images {
			out = append(out, requestImage{Role: msg.Role, MsgIdx: i + 1, URL: img})
		}
	}
	return out
}

func (m *Model) openImageViewer() tea.Cmd {
	if m.detail == nil {
		return m.setToast("Loading request...", false)
	}
	imgs := allRequestImages(m.detail)
	if len(imgs) == 0 {
		return m.setToast("No images in this request", true)
	}
	m.modal = modalImageViewer
	m.imageViewerIdx = 0
	return nil
}

func (m *Model) handleImageViewerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	imgs := allRequestImages(m.detail)
	if len(imgs) == 0 {
		m.closeModal(modalImageViewer)
		return m, nil
	}
	switch msg.String() {
	case "esc", "v", "q":
		m.closeModal(modalImageViewer)
	case "left", "h", "k", "up":
		m.imageViewerIdx = (m.imageViewerIdx - 1 + len(imgs)) % len(imgs)
	case "right", "l", "j", "down":
		m.imageViewerIdx = (m.imageViewerIdx + 1) % len(imgs)
	case "o":
		idx := clampIdx(m.imageViewerIdx, len(imgs))
		return m, m.openImageURLCmd(imgs[idx].URL)
	}
	return m, nil
}

func (m *Model) openImageCmd() tea.Cmd {
	if m.detail == nil {
		return m.setToast("Loading request...", false)
	}
	imgs := allRequestImages(m.detail)
	if len(imgs) == 0 {
		return m.setToast("No images in this request", true)
	}
	return m.openImageURLCmd(imgs[0].URL)
}

func (m *Model) openImageURLCmd(imgURL string) tea.Cmd {
	target := imgURL
	if strings.HasPrefix(imgURL, "data:image/") {
		path, err := SaveInlineImageTemp(imgURL)
		if err != nil {
			return m.setToast(err.Error(), true)
		}
		target = path
	}
	if err := openExternal(target); err != nil {
		return m.setToast(err.Error(), true)
	}
	return m.setToast("Opened image in external viewer", false)
}

func (m *Model) resendSelectedCmd() tea.Cmd {
	if m.detail == nil {
		return m.setToast("Loading request...", false)
	}
	c, base := m.client, m.ctx
	endpoint := m.detail.Request.Endpoint
	body := append([]byte(nil), m.detail.Body...)
	apiKey := m.settings.APIKey
	id := m.detail.Request.ID
	return func() tea.Msg {
		go func() {
			bg := context.Background()
			if base != nil {
				bg = base
			}
			ctx, cancel := context.WithTimeout(bg, 5*time.Minute)
			defer cancel()
			_, _ = c.ResendRequest(ctx, endpoint, body, apiKey)
		}()
		time.Sleep(25 * time.Millisecond)
		return actionDoneMsg{toast: fmt.Sprintf("Resent %s to Queue (press 1)", shortID(id)), refresh: true}
	}
}
