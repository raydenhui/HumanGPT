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
	}
	return m.claimCmd(sel.ID)
}

func (m *Model) enterToolForm() tea.Cmd {
	tool := m.toolModal.tools[m.toolModal.pickerIdx]
	fields := schema.Fields(tool.Parameters)
	m.toolModal.step = toolStepForm
	m.toolModal.fields = fields
	m.toolModal.fieldIdx = 0
	m.toolModal.validationErrs = nil

	if len(fields) == 0 {
		m.toolModal.rawMode = true
		m.toolModal.rawInput.SetValue("{}")
		m.toolModal.rawInput.Focus()
		return textarea.Blink
	}

	m.toolModal.rawMode = false
	inputs := make([]textinput.Model, len(fields))
	for i, f := range fields {
		in := textinput.New()
		in.Prompt = ""
		in.Width = 36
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
	case "j", "down":
		if m.toolModal.pickerIdx < len(m.toolModal.tools)-1 {
			m.toolModal.pickerIdx++
		}
	case "k", "up":
		if m.toolModal.pickerIdx > 0 {
			m.toolModal.pickerIdx--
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
		return m, nil
	case tea.KeyCtrlG:
		if err := m.applyGeneratedToToolForm(); err != nil {
			return m, m.setToast(err.Error(), true)
		}
		return m, nil
	case tea.KeyCtrlJ:
		m.toggleToolRawMode()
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
			return m, textinput.Blink
		}
	case tea.KeyShiftTab, tea.KeyUp:
		if len(m.toolModal.fieldInputs) > 0 {
			m.toolModal.fieldInputs[m.toolModal.fieldIdx].Blur()
			m.toolModal.fieldIdx = (m.toolModal.fieldIdx - 1 + len(m.toolModal.fieldInputs)) % len(m.toolModal.fieldInputs)
			m.toolModal.fieldInputs[m.toolModal.fieldIdx].Focus()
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

func (m *Model) renderToolModal() string {
	staged := m.stagedCalls[m.toolModal.requestID]
	var lines []string

	if m.toolModal.step == toolStepPicker {
		modalW := min(76, max(44, m.width-8))
		innerW := max(28, modalW-6)
		title := "Call Tool"
		if m.toolModal.choice.Mode == openai.ToolChoiceRequired {
			title += " (required)"
		} else if m.toolModal.choice.Mode == openai.ToolChoiceSpecific {
			title += " (forced: " + m.toolModal.choice.ForcedTool + ")"
		}
		lines = append(lines, m.theme.sectionTitle.Render(title), "")
		for i, t := range m.toolModal.tools {
			label := t.Name
			if m.toolModal.choice.Mode == openai.ToolChoiceSpecific && t.Name == m.toolModal.choice.ForcedTool {
				label += " [forced]"
			}
			if t.Description != "" {
				label += " — " + truncate(t.Description, max(20, innerW-len(label)-4))
			}
			if i == m.toolModal.pickerIdx {
				lines = append(lines, m.theme.itemSelected.Render(label))
			} else {
				lines = append(lines, m.theme.itemNormal.Render(label))
			}
		}

		selTool := m.toolModal.tools[m.toolModal.pickerIdx]
		lines = append(lines, "", m.theme.sectionTitle.Render("Selected: "+selTool.Name))
		if selTool.Description != "" {
			lines = append(lines, wrapText(selTool.Description, innerW))
		} else {
			lines = append(lines, m.theme.muted.Render("(no description provided by caller)"))
		}
		fields := schema.Fields(selTool.Parameters)
		if len(fields) == 0 {
			lines = append(lines, m.theme.muted.Render("Parameters: none"))
		} else {
			var params []string
			for _, f := range fields {
				req := ""
				if f.Required {
					req = "*"
				}
				params = append(params, fmt.Sprintf("%s%s (%s)", f.Name, req, f.Type))
			}
			lines = append(lines, m.theme.muted.Render(wrapText("Parameters: "+strings.Join(params, ", "), innerW)))
		}

		if len(staged) > 0 {
			lines = append(lines, "", m.theme.sectionTitle.Render(fmt.Sprintf("Staged (%d)", len(staged))))
			for i, c := range staged {
				lines = append(lines, m.theme.itemMeta.Render(fmt.Sprintf("  %d. %s %s", i+1, c.Name, truncate(c.Arguments, 42))))
			}
		}
		lines = append(lines, "", m.theme.muted.Render("Enter edit · g auto-gen · x undo · Ctrl+S send · Esc close"))
		return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
	}

	modalW := min(80, max(48, m.width-6))
	innerW := max(32, modalW-6)
	tool := m.toolModal.tools[m.toolModal.pickerIdx]
	modeTag := "form"
	if m.toolModal.rawMode {
		modeTag = "raw JSON"
	}
	lines = append(lines, m.theme.sectionTitle.Render(fmt.Sprintf("%s (%s)", tool.Name, modeTag)))
	if tool.Description != "" {
		lines = append(lines, m.theme.muted.Render(wrapText(tool.Description, innerW)))
	}
	lines = append(lines, "")

	if m.toolModal.rawMode {
		lines = append(lines, m.toolModal.rawInput.View())
	} else {
		for i, f := range m.toolModal.fields {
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
			label := fmt.Sprintf("%s%s (%s)", reqMark, f.Name, meta)
			if i == m.toolModal.fieldIdx {
				label = m.theme.keyHint.Render(label)
			} else {
				label = m.theme.itemNormal.Render(label)
			}
			lines = append(lines, fmt.Sprintf("%-26s %s", label, m.toolModal.fieldInputs[i].View()))
		}
		if len(m.toolModal.fields) > 0 && m.toolModal.fieldIdx < len(m.toolModal.fields) {
			cur := m.toolModal.fields[m.toolModal.fieldIdx]
			infoParts := []string{"Field " + cur.Name + ":"}
			if cur.Description != "" {
				infoParts = append(infoParts, cur.Description)
			} else {
				infoParts = append(infoParts, cur.Type)
			}
			if cur.Required {
				infoParts = append(infoParts, "(required)")
			}
			if len(cur.Enum) > 0 {
				infoParts = append(infoParts, "(use ←/→ to cycle)")
			}
			lines = append(lines, "", m.theme.muted.Render(wrapText(strings.Join(infoParts, " "), innerW)))
		}
	}

	if len(m.toolModal.validationErrs) > 0 {
		lines = append(lines, "")
		for _, errText := range m.toolModal.validationErrs {
			lines = append(lines, m.theme.toastError.Render("• "+errText))
		}
	}

	hint := "Tab field · Ctrl+G gen · Ctrl+J raw · Ctrl+E $EDITOR · Ctrl+A +add · Ctrl+S send · Esc back"
	if m.toolModal.rawMode {
		hint = "Ctrl+G gen · Ctrl+J form · Ctrl+E $EDITOR · Ctrl+A +add · Ctrl+S send · Esc back"
	}
	lines = append(lines, "", m.theme.muted.Render(lipgloss.NewStyle().Render(hint)))
	return m.theme.modalBox.Width(modalW).Render(strings.Join(lines, "\n"))
}
