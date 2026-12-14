package tui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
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
	open           bool
	step           int
	requestID      string
	tools          []openai.Tool
	pickerIdx      int
	choice         openai.ToolChoiceInfo
	rawMode        bool
	fields         []schema.Field
	fieldInputs    []textinput.Model
	fieldIdx       int
	rawInput       textarea.Model
	validationErrs []string
	descVP         viewport.Model
	descFocus      bool
}

type editorFinishedMsg struct {
	path string
	err  error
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
	rawIn.SetWidth(54)
	rawIn.SetHeight(6)

	m.composing = false
	m.composer.Blur()
	m.toolModal = toolModal{
		open:      true,
		step:      toolStepPicker,
		requestID: sel.ID,
		tools:     tools,
		pickerIdx: pickerIdx,
		choice:    choice,
		rawInput:  rawIn,
		descVP:    viewport.New(30, 8),
	}
	m.syncToolDescViewport(true)
	return m.claimCmd(sel.ID)
}

func (m *Model) toolModalDims() (modalW, innerH, leftW, rightW int) {
	w := max(52, m.width)
	h := max(16, m.height)
	modalW = min(max(50, w-4), 120)
	bodyH := max(8, h-4)
	// modalBox uses 4 lines of border+padding, plus title (1), blank (1), blank (1), hint (1) = 8.
	innerH = max(5, bodyH-8)
	contentW := max(42, modalW-6)
	leftW = max(18, contentW*42/100)
	rightW = max(20, contentW-leftW-3)
	return modalW, innerH, leftW, rightW
}

func (m *Model) syncToolDescViewport(resetTop bool) {
	if !m.toolModal.open || len(m.toolModal.tools) == 0 {
		return
	}
	_, innerH, leftW, rightW := m.toolModalDims()
	m.toolModal.rawInput.SetWidth(max(16, leftW-2))
	m.toolModal.rawInput.SetHeight(max(3, innerH-3))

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

	m.toolModal.descVP.SetContent(strings.TrimRight(b.String(), "\n"))
	if resetTop {
		m.toolModal.descVP.GotoTop()
	}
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
	_, _, leftW, _ := m.toolModalDims()
	inW := max(12, min(32, leftW-18))
	inputs := make([]textinput.Model, len(fields))
	for i, f := range fields {
		in := textinput.New()
		in.Prompt = ""
		in.Width = inW
		if f.Description != "" {
			in.Placeholder = f.Description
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
	m.toolModal.fieldInputs = inputs
	m.syncToolDescViewport(true)
	return textinput.Blink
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
		m.toolModal.open = false
		return m, nil
	case msg.Type == tea.KeyCtrlS || (msg.Type == tea.KeyEnter && msg.Alt):
		if len(m.stagedCalls[reqID]) == 0 {
			return m, m.setToast("Press Enter to configure or g to generate a call", true)
		}
		m.toolModal.open = false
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
	case tea.KeyTab, tea.KeyDown:
		if len(m.toolModal.fieldInputs) > 0 {
			m.toolModal.fieldInputs[m.toolModal.fieldIdx].Blur()
			m.toolModal.fieldIdx = (m.toolModal.fieldIdx + 1) % len(m.toolModal.fieldInputs)
			m.toolModal.fieldInputs[m.toolModal.fieldIdx].Focus()
			m.syncToolDescViewport(true)
			return m, textinput.Blink
		}
	case tea.KeyShiftTab, tea.KeyUp:
		if len(m.toolModal.fieldInputs) > 0 {
			m.toolModal.fieldInputs[m.toolModal.fieldIdx].Blur()
			m.toolModal.fieldIdx = (m.toolModal.fieldIdx - 1 + len(m.toolModal.fieldInputs)) % len(m.toolModal.fieldInputs)
			m.toolModal.fieldInputs[m.toolModal.fieldIdx].Focus()
			m.syncToolDescViewport(true)
			return m, textinput.Blink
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

func (m *Model) stageAndSubmitToolForm() (tea.Model, tea.Cmd) {
	args, ok := m.validateToolForm()
	if !ok {
		return m, nil
	}
	tool := m.toolModal.tools[m.toolModal.pickerIdx]
	m.stagedCalls[m.toolModal.requestID] = append(
		m.stagedCalls[m.toolModal.requestID],
		openai.ToolCall{Name: tool.Name, Arguments: args},
	)
	m.toolModal.open = false
	return m, m.submitComposer()
}

func (m *Model) currentToolArgs() (string, error) {
	if m.toolModal.rawMode {
		raw := strings.TrimSpace(m.toolModal.rawInput.Value())
		if raw == "" {
			return "{}", nil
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
	return nil
}

func (m *Model) toggleToolRawMode() {
	if !m.toolModal.rawMode {
		args, err := m.currentToolArgs()
		if err != nil {
			m.toolModal.validationErrs = []string{err.Error()}
			return
		}
		var buf bytes.Buffer
		if json.Indent(&buf, []byte(args), "", "  ") == nil {
			args = buf.String()
		}
		m.toolModal.rawMode = true
		m.toolModal.validationErrs = nil
		m.toolModal.rawInput.SetValue(args)
		m.toolModal.rawInput.Focus()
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
		if v, ok := obj[f.Name]; ok {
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
	editor := strings.TrimSpace(os.Getenv("VISUAL"))
	if editor == "" {
		editor = strings.TrimSpace(os.Getenv("EDITOR"))
	}
	if editor == "" {
		return m.setToast("Set $EDITOR to edit in an external editor", true)
	}
	args, err := m.currentToolArgs()
	if err != nil {
		args = "{}"
	}
	var buf bytes.Buffer
	if json.Indent(&buf, []byte(args), "", "  ") == nil {
		args = buf.String()
	}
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

	parts := strings.Fields(editor)
	cmd := exec.Command(parts[0], append(parts[1:], path)...)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		return editorFinishedMsg{path: path, err: err}
	})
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
		m.toolModal.descVP.View(),
	)
	rightBox := lipgloss.NewStyle().Width(rightW).Height(innerH).Render(rightCol)

	if m.toolModal.step == toolStepPicker {
		title := "Call Tool"
		if m.toolModal.choice.Mode == openai.ToolChoiceRequired {
			title += " (required)"
		} else if m.toolModal.choice.Mode == openai.ToolChoiceSpecific {
			title += " (forced: " + m.toolModal.choice.ForcedTool + ")"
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
			if i == m.toolModal.pickerIdx {
				leftLines = append(leftLines, m.theme.itemSelected.Width(leftW).Render(label))
			} else {
				leftLines = append(leftLines, m.theme.itemNormal.Width(leftW).Render(label))
			}
		}
		if len(staged) > 0 {
			names := make([]string, len(staged))
			for i, c := range staged {
				names[i] = c.Name
			}
			leftLines = append(leftLines, m.theme.lockedBox.Width(leftW).Render(
				truncate(fmt.Sprintf("Staged (%d): %s", len(staged), strings.Join(names, ", ")), max(10, leftW-2)),
			))
		}
		leftBox := lipgloss.NewStyle().Width(leftW).Height(innerH).Render(strings.Join(leftLines, "\n"))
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
		leftLines = append(leftLines, m.toolModal.rawInput.View())
	} else {
		errReserve := 0
		if len(m.toolModal.validationErrs) > 0 {
			errReserve = 2
		}
		fieldRows := max(2, innerH-errReserve)
		start, end := visibleWindow(len(m.toolModal.fields), m.toolModal.fieldIdx, fieldRows)
		labelW := max(10, min(22, leftW/2))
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
			rawLabel := truncate(fmt.Sprintf("%s%s (%s)", reqMark, f.Name, meta), labelW)
			padded := fmt.Sprintf("%-*s", labelW, rawLabel)
			if i == m.toolModal.fieldIdx {
				padded = m.theme.keyHint.Render(padded)
			} else {
				padded = m.theme.itemNormal.Render(padded)
			}
			leftLines = append(leftLines, truncate(padded+" "+m.toolModal.fieldInputs[i].View(), leftW))
		}
	}
	if len(m.toolModal.validationErrs) > 0 {
		leftLines = append(leftLines, m.theme.toastError.Render("• "+truncate(m.toolModal.validationErrs[0], max(12, leftW-3))))
	}
	leftBox := lipgloss.NewStyle().Width(leftW).Height(innerH).Render(strings.Join(leftLines, "\n"))
	divider := m.theme.muted.Render(strings.TrimSuffix(strings.Repeat("│\n", innerH), "\n"))
	columns := lipgloss.JoinHorizontal(lipgloss.Top, leftBox, " ", divider, " ", rightBox)

	hint := "Tab field · PgUp/Dn scroll desc · Ctrl+G gen · Ctrl+J raw · Ctrl+E $EDITOR · Ctrl+A +add · Ctrl+S send"
	if m.toolModal.rawMode {
		hint = "PgUp/Dn scroll desc · Ctrl+G gen · Ctrl+J form · Ctrl+E $EDITOR · Ctrl+A +add · Ctrl+S send · Esc back"
	}
	lines := []string{
		m.theme.sectionTitle.Render(truncate(fmt.Sprintf("%s (%s)", selTool.Name, modeTag), modalW-6)),
		"",
		columns,
		"",
		m.theme.muted.Render(truncate(hint, modalW-6)),
	}
	return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
}
