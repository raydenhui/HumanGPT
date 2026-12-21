package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/schema"
)

const (
	toolStepPicker = iota
	toolStepForm
)

type toolModal struct {
	step           int
	requestID      string
	tools          []openai.Tool
	pickerIdx      int
	choice         openai.ToolChoiceInfo
	singleCall     bool
	rawMode        bool
	fields         []schema.Field
	fieldInputs    []textarea.Model
	fieldIdx       int
	rawInput       textarea.Model
	validationErrs []string
	descVP         viewport.Model
	descFocus      bool
}

func isParallelToolCallsFalse(body []byte) bool {
	if len(body) == 0 {
		return false
	}
	var doc struct {
		ParallelToolCalls *bool `json:"parallel_tool_calls"`
	}
	return json.Unmarshal(body, &doc) == nil && doc.ParallelToolCalls != nil && !*doc.ParallelToolCalls
}

type editorFinishedMsg struct {
	target    string
	requestID string
	path      string
	fromForm  bool
	err       error
}

func (m *Model) openToolModal() tea.Cmd {
	sel := m.selectedItem()
	if sel == nil {
		return nil
	}
	if m.detail == nil || m.detail.Request.ID != sel.ID {
		return m.setToast("Loading request...", false)
	}
	choice := openai.ParseToolChoice(m.detail.Summary.ToolChoice)
	if choice.Mode == openai.ToolChoiceNone {
		return m.setToast("tool_choice is none — tool calls disabled", true)
	}
	tools := m.detail.Summary.Tools
	if len(tools) == 0 {
		return m.setToast("No tools offered in this request", true)
	}

	pickerIdx := 0
	if choice.Mode == openai.ToolChoiceSpecific {
		for i, t := range tools {
			if t.Name == choice.ForcedTool {
				pickerIdx = i
				break
			}
		}
	}

	rawIn := textarea.New()
	rawIn.Placeholder = "{}"
	rawIn.ShowLineNumbers = false
	rawIn.Prompt = ""
	rawIn.CharLimit = 0
	rawIn.SetWidth(54)
	rawIn.SetHeight(6)

	m.clearSelection()
	m.composing = false
	m.composer.Blur()
	m.modal = modalTool
	m.toolModal = toolModal{
		step:       toolStepPicker,
		requestID:  sel.ID,
		tools:      tools,
		pickerIdx:  pickerIdx,
		choice:     choice,
		singleCall: isParallelToolCallsFalse(m.detail.Body),
		rawInput:   rawIn,
		descVP:     viewport.New(30, 8),
	}
	m.syncToolDescViewport(true)
	return m.claimCmd(sel.ID)
}

func (m *Model) toolModalDims() (modalW, innerH, leftW, rightW int) {
	w := max(52, m.width)
	h := max(16, m.height)
	modalW = min(max(50, w-4), 160)
	bodyH := max(8, h-4)
	// modalBox uses 4 lines of border+padding, plus title (1), blank (1), blank (1), hint (1) = 8.
	innerH = max(5, bodyH-8)
	contentW := max(42, modalW-6)
	if m.toolModal.step == toolStepForm {
		leftW = max(24, contentW*55/100)
	} else {
		leftW = max(18, contentW*42/100)
	}
	rightW = max(18, contentW-leftW-3)
	leftW = max(18, contentW-rightW-3)
	return modalW, innerH, leftW, rightW
}

func toolFormFocusedHeight(avail, numFields int) int {
	if numFields <= 1 {
		return max(2, min(8, avail-1))
	}
	h := min(5, max(2, avail-3))
	return min(h, max(1, avail-1))
}

func (m *Model) syncToolFormWidths() {
	if m.modal != modalTool || len(m.toolModal.tools) == 0 {
		return
	}
	_, innerH, leftW, _ := m.toolModalDims()
	errReserve := 0
	if len(m.toolModal.validationErrs) > 0 {
		errReserve = 1
	}
	avail := max(3, innerH-errReserve)
	focusedH := toolFormFocusedHeight(avail, len(m.toolModal.fields))
	for i := range m.toolModal.fieldInputs {
		m.toolModal.fieldInputs[i].SetWidth(max(14, leftW))
		m.toolModal.fieldInputs[i].SetHeight(focusedH)
	}
	m.toolModal.rawInput.SetWidth(max(16, leftW-2))
	m.toolModal.rawInput.SetHeight(max(3, innerH-3))
}

func (m *Model) syncToolDescViewport(resetTop bool) {
	if m.modal != modalTool || len(m.toolModal.tools) == 0 {
		return
	}
	m.syncToolFormWidths()
	_, innerH, _, rightW := m.toolModalDims()

	m.toolModal.descVP.Width = rightW
	m.toolModal.descVP.Height = max(3, innerH-1) // 1 line reserved for pane header

	selTool := m.toolModal.tools[m.toolModal.pickerIdx]
	var b strings.Builder

	if m.toolModal.step == toolStepForm && len(m.toolModal.fields) > 0 && m.toolModal.fieldIdx < len(m.toolModal.fields) {
		f := m.toolModal.fields[m.toolModal.fieldIdx]
		req := ""
		if f.Required {
			req = " (required)"
		}
		b.WriteString(m.theme.keyHint.Render("Field: "+f.Name+" ("+f.Type+")"+req) + "\n")
		if f.Description != "" {
			b.WriteString(wrapText(f.Description, rightW) + "\n")
		} else {
			b.WriteString(m.theme.muted.Render("No parameter description provided.") + "\n")
		}
		if len(f.Enum) > 0 {
			var opts []string
			for _, o := range f.Enum {
				opts = append(opts, schema.FormatFieldValue(o))
			}
			b.WriteString(m.theme.muted.Render(wrapText("Enum (←/→): "+strings.Join(opts, " | "), rightW)) + "\n")
		}
		b.WriteString("\n" + m.theme.sectionTitle.Render("Tool Tutorial") + "\n")
	}

	if selTool.Description != "" {
		b.WriteString(wrapText(selTool.Description, rightW) + "\n")
	} else {
		b.WriteString(m.theme.muted.Render("(no description provided by caller)") + "\n")
	}

	if m.toolModal.step == toolStepPicker {
		fields := schema.Fields(selTool.Parameters)
		b.WriteString("\n" + m.theme.sectionTitle.Render(fmt.Sprintf("Parameters (%d)", len(fields))) + "\n")
		if len(fields) == 0 {
			b.WriteString(m.theme.muted.Render("None") + "\n")
		} else {
			for _, f := range fields {
				req := ""
				if f.Required {
					req = "*"
				}
				b.WriteString("• " + m.theme.keyHint.Render(f.Name+req) + " (" + f.Type + ")\n")
				if f.Description != "" {
					b.WriteString("  " + strings.ReplaceAll(wrapText(f.Description, max(12, rightW-2)), "\n", "\n  ") + "\n")
				}
			}
		}
	}

	if resetTop && m.selection.target == selToolDesc {
		m.selection.clear()
	}
	m.toolDescBaseContent = strings.TrimRight(b.String(), "\n")
	m.renderToolDescViewportContent()
	if resetTop {
		m.toolModal.descVP.GotoTop()
	}
}

func (m *Model) renderToolDescViewportContent() {
	yOff := m.toolModal.descVP.YOffset
	content := m.toolDescBaseContent
	if m.selection.target == selToolDesc && m.selection.active() {
		start, end := m.selection.bounds()
		content = applyTextSelection(content, start, end, lipgloss.NewStyle().Reverse(true))
	}
	m.toolModal.descVP.SetContent(content)
	m.toolModal.descVP.SetYOffset(yOff)
}

func (m *Model) enterToolForm() tea.Cmd {
	tool := m.toolModal.tools[m.toolModal.pickerIdx]
	fields := schema.Fields(tool.Parameters)
	m.toolModal.step = toolStepForm
	m.toolModal.descFocus = false
	m.toolModal.fields = fields
	m.toolModal.fieldIdx = 0
	m.toolModal.validationErrs = nil

	if len(fields) == 0 {
		m.toolModal.rawMode = true
		m.toolModal.rawInput.SetValue("{}")
		m.toolModal.rawInput.Focus()
		m.syncToolDescViewport(true)
		return textarea.Blink
	}

	m.toolModal.rawMode = false
	inputs := make([]textarea.Model, len(fields))
	for i, f := range fields {
		in := textarea.New()
		in.ShowLineNumbers = false
		in.Prompt = "│ "
		in.FocusedStyle.Prompt = m.theme.keyHint
		in.BlurredStyle.Prompt = m.theme.muted
		in.CharLimit = 0
		if f.Description != "" {
			in.Placeholder = strings.Join(strings.Fields(f.Description), " ")
		} else if f.Type != "" {
			in.Placeholder = f.Type
		}
		if f.Default != nil {
			in.SetValue(schema.FormatFieldValue(f.Default))
		} else if len(f.Enum) > 0 {
			in.SetValue(schema.FormatFieldValue(f.Enum[0]))
		}
		inputs[i] = in
	}
	inputs[0].Focus()
	inputs[0].CursorEnd()
	m.toolModal.fieldInputs = inputs
	m.syncToolDescViewport(true)
	return textarea.Blink
}

func (m *Model) handleToolModalKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.toolModal.step == toolStepPicker {
		return m.handleToolPickerKey(msg)
	}
	return m.handleToolFormKey(msg)
}

func (m *Model) handleToolPickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	reqID := m.toolModal.requestID
	if m.toolModal.descFocus {
		switch msg.String() {
		case "j", "down":
			m.toolModal.descVP.LineDown(1)
			return m, nil
		case "k", "up":
			m.toolModal.descVP.LineUp(1)
			return m, nil
		case "pgdown", "ctrl+d", " ":
			m.toolModal.descVP.HalfViewDown()
			return m, nil
		case "pgup", "ctrl+u":
			m.toolModal.descVP.HalfViewUp()
			return m, nil
		case "g", "home":
			m.toolModal.descVP.GotoTop()
			return m, nil
		case "G", "end":
			m.toolModal.descVP.GotoBottom()
			return m, nil
		case "tab", "esc", "h", "left":
			m.toolModal.descFocus = false
			return m, nil
		}
	}

	switch {
	case msg.Type == tea.KeyEsc:
		m.closeModal(modalTool)
		return m, nil
	case msg.Type == tea.KeyCtrlS || (msg.Type == tea.KeyEnter && msg.Alt):
		if len(m.stagedCalls[reqID]) == 0 {
			return m, m.setToast("Press Enter to configure or g to generate a call", true)
		}
		m.closeModal(modalTool)
		return m, m.submitComposer()
	case msg.Type == tea.KeyEnter:
		return m, m.enterToolForm()
	case msg.Type == tea.KeyBackspace:
		staged := m.stagedCalls[reqID]
		if len(staged) > 0 {
			m.stagedCalls[reqID] = staged[:len(staged)-1]
			return m, m.setToast("Removed last staged tool call", false)
		}
		return m, nil
	}

	switch msg.String() {
	case "tab", "l", "right":
		m.toolModal.descFocus = true
	case "J":
		m.toolModal.descVP.LineDown(3)
	case "K":
		m.toolModal.descVP.LineUp(3)
	case "pgdown", "ctrl+d":
		m.toolModal.descVP.HalfViewDown()
	case "pgup", "ctrl+u":
		m.toolModal.descVP.HalfViewUp()
	case "j", "down":
		if m.toolModal.pickerIdx < len(m.toolModal.tools)-1 {
			m.toolModal.pickerIdx++
			m.syncToolDescViewport(true)
		}
	case "k", "up":
		if m.toolModal.pickerIdx > 0 {
			m.toolModal.pickerIdx--
			m.syncToolDescViewport(true)
		}
	case "g":
		if m.toolModal.singleCall && len(m.stagedCalls[reqID]) >= 1 {
			return m, m.setToast("parallel_tool_calls is false — only 1 tool call allowed (press x to undo)", true)
		}
		tool := m.toolModal.tools[m.toolModal.pickerIdx]
		args, err := schema.GenerateJSON(tool.Parameters, false)
		if err != nil {
			return m, m.setToast(err.Error(), true)
		}
		if errs := schema.Validate(tool.Parameters, args); len(errs) > 0 {
			return m, m.setToast(errs[0], true)
		}
		m.stagedCalls[reqID] = append(m.stagedCalls[reqID], openai.ToolCall{Name: tool.Name, Arguments: args})
		return m, m.setToast("Staged "+tool.Name, false)
	case "x":
		staged := m.stagedCalls[reqID]
		if len(staged) > 0 {
			m.stagedCalls[reqID] = staged[:len(staged)-1]
			return m, m.setToast("Removed last staged tool call", false)
		}
	}
	return m, nil
}

func (m *Model) handleToolFormKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.toolModal.step = toolStepPicker
		m.toolModal.validationErrs = nil
		m.syncToolDescViewport(true)
		return m, nil
	case tea.KeyPgDown, tea.KeyCtrlD:
		m.toolModal.descVP.HalfViewDown()
		return m, nil
	case tea.KeyPgUp, tea.KeyCtrlU:
		m.toolModal.descVP.HalfViewUp()
		return m, nil
	case tea.KeyCtrlG:
		if err := m.applyGeneratedToToolForm(); err != nil {
			return m, m.setToast(err.Error(), true)
		}
		return m, nil
	case tea.KeyCtrlJ:
		m.toggleToolRawMode()
		m.syncToolDescViewport(false)
		return m, nil
	case tea.KeyCtrlE:
		return m, m.openExternalEditor()
	case tea.KeyCtrlA:
		if m.toolModal.singleCall && len(m.stagedCalls[m.toolModal.requestID]) >= 1 {
			return m, m.setToast("parallel_tool_calls is false — only 1 tool call allowed (press x to undo)", true)
		}
		args, ok := m.validateToolForm()
		if !ok {
			return m, nil
		}
		tool := m.toolModal.tools[m.toolModal.pickerIdx]
		m.stagedCalls[m.toolModal.requestID] = append(
			m.stagedCalls[m.toolModal.requestID],
			openai.ToolCall{Name: tool.Name, Arguments: args},
		)
		m.toolModal.step = toolStepPicker
		m.syncToolDescViewport(true)
		return m, m.setToast("Staged "+tool.Name, false)
	case tea.KeyCtrlS:
		return m.stageAndSubmitToolForm()
	case tea.KeyEnter:
		if msg.Alt {
			return m.stageAndSubmitToolForm()
		}
	}

	if m.toolModal.rawMode {
		var cmd tea.Cmd
		m.toolModal.rawInput, cmd = m.toolModal.rawInput.Update(msg)
		m.toolModal.validationErrs = nil
		return m, cmd
	}

	switch msg.Type {
	case tea.KeyTab:
		return m, m.focusToolField(m.toolModal.fieldIdx + 1)
	case tea.KeyShiftTab:
		return m, m.focusToolField(m.toolModal.fieldIdx - 1)
	case tea.KeyUp:
		if len(m.toolModal.fieldInputs) > 0 {
			cur := &m.toolModal.fieldInputs[m.toolModal.fieldIdx]
			if cur.Line() == 0 && cur.LineInfo().RowOffset == 0 {
				return m, m.focusToolField(m.toolModal.fieldIdx - 1)
			}
		}
	case tea.KeyDown:
		if len(m.toolModal.fieldInputs) > 0 {
			cur := &m.toolModal.fieldInputs[m.toolModal.fieldIdx]
			li := cur.LineInfo()
			if cur.Line() >= cur.LineCount()-1 && li.RowOffset >= max(0, li.Height-1) {
				return m, m.focusToolField(m.toolModal.fieldIdx + 1)
			}
		}
	case tea.KeyEnter:
		if len(m.toolModal.fieldInputs) > 0 {
			f := m.toolModal.fields[m.toolModal.fieldIdx]
			if len(f.Enum) > 0 || f.Type == "integer" || f.Type == "number" || f.Type == "boolean" || f.Type == "null" {
				return m, m.focusToolField(m.toolModal.fieldIdx + 1)
			}
		}
	case tea.KeyLeft:
		if m.cycleEnum(-1) {
			return m, nil
		}
	case tea.KeyRight, tea.KeyCtrlN:
		if m.cycleEnum(1) {
			return m, nil
		}
	}

	if len(m.toolModal.fieldInputs) > 0 {
		var cmd tea.Cmd
		idx := m.toolModal.fieldIdx
		m.toolModal.fieldInputs[idx], cmd = m.toolModal.fieldInputs[idx].Update(msg)
		m.toolModal.validationErrs = nil
		return m, cmd
	}
	return m, nil
}

func (m *Model) focusToolField(nextIdx int) tea.Cmd {
	n := len(m.toolModal.fieldInputs)
	if n == 0 {
		return nil
	}
	m.toolModal.fieldInputs[m.toolModal.fieldIdx].Blur()
	m.toolModal.fieldIdx = ((nextIdx % n) + n) % n
	m.toolModal.fieldInputs[m.toolModal.fieldIdx].Focus()
	m.toolModal.fieldInputs[m.toolModal.fieldIdx].CursorEnd()
	m.syncToolDescViewport(true)
	return textarea.Blink
}

func (m *Model) stageAndSubmitToolForm() (tea.Model, tea.Cmd) {
	if m.toolModal.singleCall && len(m.stagedCalls[m.toolModal.requestID]) >= 1 {
		return m, m.setToast("parallel_tool_calls is false — only 1 tool call allowed (press x to undo)", true)
	}
	args, ok := m.validateToolForm()
	if !ok {
		return m, nil
	}
	tool := m.toolModal.tools[m.toolModal.pickerIdx]
	m.stagedCalls[m.toolModal.requestID] = append(
		m.stagedCalls[m.toolModal.requestID],
		openai.ToolCall{Name: tool.Name, Arguments: args},
	)
	m.closeModal(modalTool)
	return m, m.submitComposer()
}

func (m *Model) currentToolArgs() (string, error) {
	if m.toolModal.rawMode {
		raw := strings.TrimSpace(m.toolModal.rawInput.Value())
		if raw == "" {
			return "{}", nil
		}
		if len(m.toolModal.tools) > 0 && m.toolModal.pickerIdx < len(m.toolModal.tools) {
			tool := m.toolModal.tools[m.toolModal.pickerIdx]
			raw = schema.StripOptionalNulls(tool.Parameters, raw)
		}
		return raw, nil
	}
	values := make(map[string]string, len(m.toolModal.fields))
	for i, f := range m.toolModal.fields {
		if v := m.toolModal.fieldInputs[i].Value(); v != "" {
			values[f.Name] = v
		}
	}
	return schema.BuildObject(m.toolModal.fields, values)
}

func (m *Model) currentToolEditorJSON() string {
	if m.toolModal.rawMode {
		raw := strings.TrimSpace(m.toolModal.rawInput.Value())
		if (raw == "" || raw == "{}") && len(m.toolModal.fields) > 0 {
			if out, err := schema.BuildEditorObject(m.toolModal.fields, nil); err == nil {
				return out
			}
		}
		if raw == "" {
			return "{}"
		}
		var buf bytes.Buffer
		if json.Indent(&buf, []byte(raw), "", "  ") == nil {
			return buf.String()
		}
		return raw
	}
	values := make(map[string]string, len(m.toolModal.fields))
	for i, f := range m.toolModal.fields {
		if i < len(m.toolModal.fieldInputs) {
			values[f.Name] = m.toolModal.fieldInputs[i].Value()
		}
	}
	out, err := schema.BuildEditorObject(m.toolModal.fields, values)
	if err != nil {
		return "{}"
	}
	return out
}

func (m *Model) applyJSONToToolForm(raw string) bool {
	if len(m.toolModal.fields) == 0 {
		return false
	}
	dec := json.NewDecoder(strings.NewReader(strings.TrimSpace(raw)))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return false
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return false
	}
	known := make(map[string]bool, len(m.toolModal.fields))
	for _, f := range m.toolModal.fields {
		known[f.Name] = true
	}
	for k := range obj {
		if !known[k] {
			return false
		}
	}
	for i, f := range m.toolModal.fields {
		if v, ok := obj[f.Name]; ok && (v != nil || f.Nullable) {
			m.toolModal.fieldInputs[i].SetValue(schema.FormatFieldValue(v))
		} else {
			m.toolModal.fieldInputs[i].SetValue("")
		}
	}
	return true
}

func (m *Model) validateToolForm() (string, bool) {
	args, err := m.currentToolArgs()
	if err != nil {
		m.toolModal.validationErrs = []string{err.Error()}
		return "", false
	}
	tool := m.toolModal.tools[m.toolModal.pickerIdx]
	if errs := schema.Validate(tool.Parameters, args); len(errs) > 0 {
		m.toolModal.validationErrs = errs
		return "", false
	}
	m.toolModal.validationErrs = nil
	return args, true
}

func (m *Model) applyGeneratedToToolForm() error {
	tool := m.toolModal.tools[m.toolModal.pickerIdx]
	m.toolModal.validationErrs = nil
	if m.toolModal.rawMode {
		gen, err := schema.GenerateJSON(tool.Parameters, true)
		if err != nil {
			return err
		}
		m.toolModal.rawInput.SetValue(gen)
		return nil
	}
	val, err := schema.Generate(tool.Parameters)
	if err != nil {
		return err
	}
	obj, _ := val.(map[string]any)
	for i, f := range m.toolModal.fields {
		if fv, ok := obj[f.Name]; ok {
			m.toolModal.fieldInputs[i].SetValue(schema.FormatFieldValue(fv))
		}
	}
	if len(m.toolModal.fieldInputs) > 0 && m.toolModal.fieldIdx < len(m.toolModal.fieldInputs) {
		m.toolModal.fieldInputs[m.toolModal.fieldIdx].CursorEnd()
	}
	return nil
}

func (m *Model) toggleToolRawMode() {
	if !m.toolModal.rawMode {
		args := m.currentToolEditorJSON()
		m.toolModal.rawMode = true
		m.toolModal.validationErrs = nil
		m.toolModal.rawInput.SetValue(args)
		m.toolModal.rawInput.Focus()
		m.toolModal.rawInput.CursorEnd()
		return
	}

	if len(m.toolModal.fields) == 0 {
		m.toolModal.validationErrs = []string{"This tool has no object properties"}
		return
	}
	var obj map[string]any
	dec := json.NewDecoder(strings.NewReader(strings.TrimSpace(m.toolModal.rawInput.Value())))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil || obj == nil {
		m.toolModal.validationErrs = []string{"Raw JSON must be a JSON object to switch to form mode"}
		return
	}
	for i, f := range m.toolModal.fields {
		if v, ok := obj[f.Name]; ok && (v != nil || f.Nullable) {
			m.toolModal.fieldInputs[i].SetValue(schema.FormatFieldValue(v))
		} else {
			m.toolModal.fieldInputs[i].SetValue("")
		}
	}
	m.toolModal.rawMode = false
	m.toolModal.validationErrs = nil
	if len(m.toolModal.fieldInputs) > 0 {
		m.toolModal.fieldIdx = clampIdx(m.toolModal.fieldIdx, len(m.toolModal.fieldInputs))
		m.toolModal.fieldInputs[m.toolModal.fieldIdx].Focus()
		m.toolModal.fieldInputs[m.toolModal.fieldIdx].CursorEnd()
	}
}

func (m *Model) cycleEnum(dir int) bool {
	if m.toolModal.rawMode || len(m.toolModal.fields) == 0 {
		return false
	}
	f := m.toolModal.fields[m.toolModal.fieldIdx]
	if len(f.Enum) == 0 {
		return false
	}
	cur := m.toolModal.fieldInputs[m.toolModal.fieldIdx].Value()
	idx := -1
	for i, opt := range f.Enum {
		if schema.FormatFieldValue(opt) == cur {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = 0
	} else {
		idx = (idx + dir + len(f.Enum)) % len(f.Enum)
	}
	m.toolModal.fieldInputs[m.toolModal.fieldIdx].SetValue(schema.FormatFieldValue(f.Enum[idx]))
	m.toolModal.validationErrs = nil
	return true
}

func (m *Model) openExternalEditor() tea.Cmd {
	bin, editorArgs, err := resolveEditor(editorGOOS, os.Getenv, editorLookPath)
	if err != nil {
		return m.setToast(err.Error(), true)
	}
	args := m.currentToolEditorJSON()
	tmp, err := os.CreateTemp("", "humangpt-args-*.json")
	if err != nil {
		return m.setToast(err.Error(), true)
	}
	path := tmp.Name()
	if _, err := tmp.WriteString(args + "\n"); err != nil {
		tmp.Close()
		os.Remove(path)
		return m.setToast(err.Error(), true)
	}
	tmp.Close()

	fromForm := !m.toolModal.rawMode
	cmd := exec.Command(bin, append(editorArgs, path)...)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return editorFinishedMsg{target: "tool", path: path, fromForm: fromForm, err: err}
	})
}

func visibleFieldWindow(total, focused, availLines, focusedLines, unfocusedLines int) (start, end int) {
	if total <= 0 || availLines <= 0 {
		return 0, 0
	}
	focused = clampIdx(focused, total)
	start, end = focused, focused+1
	used := focusedLines
	for start > 0 || end < total {
		progressed := false
		if end < total && used+unfocusedLines <= availLines {
			end++
			used += unfocusedLines
			progressed = true
		}
		if start > 0 && used+unfocusedLines <= availLines {
			start--
			used += unfocusedLines
			progressed = true
		}
		if !progressed {
			break
		}
	}
	return start, end
}

func visibleWindow(total, selected, maxRows int) (start, end int) {
	if total <= 0 || maxRows <= 0 {
		return 0, 0
	}
	if total <= maxRows {
		return 0, total
	}
	start = max(0, selected-maxRows/2)
	if start+maxRows > total {
		start = total - maxRows
	}
	return start, start + maxRows
}

func (m *Model) renderToolModal() string {
	staged := m.stagedCalls[m.toolModal.requestID]
	modalW, innerH, leftW, rightW := m.toolModalDims()
	selTool := m.toolModal.tools[m.toolModal.pickerIdx]

	// Right pane: scrollable full tutorial & parameter documentation.
	rightHeader := m.theme.sectionTitle.Render("Selected: " + selTool.Name)
	if m.toolModal.descVP.TotalLineCount() > m.toolModal.descVP.Height {
		pct := int(m.toolModal.descVP.ScrollPercent() * 100)
		badge := fmt.Sprintf("[%d%% · Tab/PgDn]", pct)
		if m.toolModal.descFocus {
			badge = fmt.Sprintf("[SCROLL %d%% · j/k · Esc]", pct)
		}
		rightHeader += " " + m.theme.keyHint.Render(badge)
	}
	rightCol := lipgloss.JoinVertical(
		lipgloss.Left,
		truncate(rightHeader, rightW),
		m.mark("tool:desc", m.toolModal.descVP.View()),
	)
	rightBox := lipgloss.NewStyle().Width(rightW).Height(innerH).Render(rightCol)

	if m.toolModal.step == toolStepPicker {
		title := "Call Tool"
		if m.toolModal.choice.Mode == openai.ToolChoiceRequired {
			title += " (required)"
		} else if m.toolModal.choice.Mode == openai.ToolChoiceSpecific {
			title += " (forced: " + m.toolModal.choice.ForcedTool + ")"
		}
		if m.toolModal.singleCall {
			title += " [single tool call]"
		}

		var leftLines []string
		stagedReserve := 0
		if len(staged) > 0 {
			stagedReserve = 1
		}
		listRows := max(2, innerH-stagedReserve)
		start, end := visibleWindow(len(m.toolModal.tools), m.toolModal.pickerIdx, listRows)
		for i := start; i < end; i++ {
			t := m.toolModal.tools[i]
			label := t.Name
			if m.toolModal.choice.Mode == openai.ToolChoiceSpecific && t.Name == m.toolModal.choice.ForcedTool {
				label += " [forced]"
			}
			label = truncate(label, max(8, leftW-1))
			var row string
			if i == m.toolModal.pickerIdx {
				row = m.theme.itemSelected.Width(leftW).Render(label)
			} else {
				row = m.theme.itemNormal.Width(leftW).Render(label)
			}
			leftLines = append(leftLines, m.mark(fmt.Sprintf("tool:item:%d", i), row))
		}
		if len(staged) > 0 {
			names := make([]string, len(staged))
			for i, c := range staged {
				names[i] = c.Name
			}
			leftLines = append(leftLines, m.mark("tool:staged", m.theme.lockedBox.Width(leftW).Render(
				truncate(fmt.Sprintf("Staged (%d): %s", len(staged), strings.Join(names, ", ")), max(10, leftW-2)),
			)))
		}
		leftBox := m.mark("tool:list", lipgloss.NewStyle().Width(leftW).Height(innerH).Render(strings.Join(leftLines, "\n")))
		divider := m.theme.muted.Render(strings.TrimSuffix(strings.Repeat("│\n", innerH), "\n"))
		columns := lipgloss.JoinHorizontal(lipgloss.Top, leftBox, " ", divider, " ", rightBox)

		hint := "Enter form · g gen · x undo · Tab scroll desc · Ctrl+S send · Esc close"
		if m.toolModal.descFocus {
			hint = "j/k/↑/↓ scroll · PgUp/Dn page · g/G top/end · Tab/Esc back to list"
		}
		lines := []string{
			m.theme.sectionTitle.Render(truncate(title, modalW-6)),
			"",
			columns,
			"",
			m.theme.muted.Render(truncate(hint, modalW-6)),
		}
		return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
	}

	modeTag := "form"
	if m.toolModal.rawMode {
		modeTag = "raw JSON"
	}
	var leftLines []string
	if m.toolModal.rawMode {
		leftLines = append(leftLines, m.mark("tool:raw", m.toolModal.rawInput.View()))
	} else {
		errReserve := 0
		if len(m.toolModal.validationErrs) > 0 {
			errReserve = 1
		}
		avail := max(3, innerH-errReserve)
		focusedH := toolFormFocusedHeight(avail, len(m.toolModal.fields))
		start, end := visibleFieldWindow(len(m.toolModal.fields), m.toolModal.fieldIdx, avail, 1+focusedH, 2)
		for i := start; i < end; i++ {
			f := m.toolModal.fields[i]
			reqMark := " "
			if f.Required {
				reqMark = "*"
			}
			meta := f.Type
			if len(f.Enum) > 0 {
				var opts []string
				for _, o := range f.Enum {
					opts = append(opts, schema.FormatFieldValue(o))
				}
				meta = "enum[" + strings.Join(opts, "|") + "]"
			}
			posTag := ""
			if end-start < len(m.toolModal.fields) {
				posTag = fmt.Sprintf(" [%d/%d]", i+1, len(m.toolModal.fields))
			}
			var fieldBlock string
			if i == m.toolModal.fieldIdx {
				label := m.theme.keyHint.Render(truncate(fmt.Sprintf("▸ %s%s (%s)%s", reqMark, f.Name, meta, posTag), leftW))
				fieldBlock = lipgloss.NewStyle().Width(leftW).Render(label + "\n" + m.toolModal.fieldInputs[i].View())
			} else {
				label := m.theme.itemNormal.Render(truncate(fmt.Sprintf("  %s%s (%s)", reqMark, f.Name, meta), leftW))
				val := m.toolModal.fieldInputs[i].Value()
				preview := strings.ReplaceAll(val, "\r\n", " ↵ ")
				preview = strings.ReplaceAll(preview, "\n", " ↵ ")
				var prevLine string
				if preview == "" {
					ph := f.Type
					if f.Description != "" {
						ph = strings.Join(strings.Fields(f.Description), " ")
					}
					if ph == "" {
						ph = "(empty)"
					}
					prevLine = m.theme.muted.Render(truncate("  "+ph, leftW))
				} else {
					prevLine = m.theme.itemNormal.Render(truncate("  "+preview, leftW))
				}
				fieldBlock = lipgloss.NewStyle().Width(leftW).Render(label + "\n" + prevLine)
			}
			leftLines = append(leftLines, m.mark(fmt.Sprintf("tool:field:%d", i), fieldBlock))
		}
	}
	if len(m.toolModal.validationErrs) > 0 {
		leftLines = append(leftLines, m.theme.toastError.Render("• "+truncate(m.toolModal.validationErrs[0], max(12, leftW-3))))
	}
	leftBox := lipgloss.NewStyle().Width(leftW).Height(innerH).Render(strings.Join(leftLines, "\n"))
	divider := m.theme.muted.Render(strings.TrimSuffix(strings.Repeat("│\n", innerH), "\n"))
	columns := lipgloss.JoinHorizontal(lipgloss.Top, leftBox, " ", divider, " ", rightBox)

	hint := "Tab field · PgUp/Dn scroll desc · Ctrl+G gen · Ctrl+J raw · Ctrl+E editor · Ctrl+A +add · Ctrl+S send"
	if m.toolModal.rawMode {
		hint = "PgUp/Dn scroll desc · Ctrl+G gen · Ctrl+J form · Ctrl+E editor · Ctrl+A +add · Ctrl+S send · Esc back"
	}
	formTitle := fmt.Sprintf("%s (%s)", selTool.Name, modeTag)
	if m.toolModal.singleCall {
		formTitle += " [single tool call]"
	}
	lines := []string{
		m.theme.sectionTitle.Render(truncate(formTitle, modalW-6)),
		"",
		columns,
		"",
		m.theme.muted.Render(truncate(hint, modalW-6)),
	}
	return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
}
