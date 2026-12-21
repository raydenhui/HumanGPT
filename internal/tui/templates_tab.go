package tui

import (
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
)

func (m *Model) handleTemplatePickerKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.closeModal(modalTplPicker)
	case "j", "down":
		if m.tplPickIdx < len(m.templates)-1 {
			m.tplPickIdx++
		}
	case "k", "up":
		if m.tplPickIdx > 0 {
			m.tplPickIdx--
		}
	case "enter":
		m.closeModal(modalTplPicker)
		if len(m.templates) == 0 {
			return m, nil
		}
		tpl := m.templates[m.tplPickIdx]
		sel := m.selectedItem()
		if sel == nil {
			return m, nil
		}
		cur := m.drafts[sel.ID]
		if m.composing {
			cur = m.composer.Value()
		}
		next := cur
		if next != "" && !strings.HasSuffix(next, "\n") {
			next += "\n"
		}
		next += tpl.Body
		var cmds []tea.Cmd
		if m.isLiveWordChunk(sel) {
			deltas, tail := LockWords(next)
			for _, d := range deltas {
				m.locked[sel.ID] += d
				m.deltaQueue = append(m.deltaQueue, deltaWork{requestID: sel.ID, text: d})
			}
			next = tail
			if len(deltas) > 0 {
				cmds = append(cmds, m.flushDeltaQueue())
			}
		} else if m.isLiveCharChunk(sel) {
			if c := m.syncAndFlushCharChunk(sel.ID, next); c != nil {
				cmds = append(cmds, c)
			}
			next = m.drafts[sel.ID]
		}
		m.drafts[sel.ID] = next
		m.composing = true
		m.composer.Focus()
		m.composer.SetValue(next)
		m.composer.CursorEnd()
		cmds = append(cmds, textarea.Blink)
		return m, tea.Batch(cmds...)
	}
	return m, nil
}

func (m *Model) handleTemplatesKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "j", "down":
		if m.tplIdx < len(m.templates)-1 {
			m.tplIdx++
		}
	case "k", "up":
		if m.tplIdx > 0 {
			m.tplIdx--
		}
	case "n":
		m.modal = modalTplEditor
		m.tplFocusBody = false
		m.tplNameInput.SetValue("")
		m.tplBodyInput.SetValue("")
		m.tplNameInput.Focus()
		m.tplBodyInput.Blur()
		return m, textinput.Blink
	case "e", "enter":
		if len(m.templates) == 0 {
			return m, nil
		}
		t := m.templates[m.tplIdx]
		m.modal = modalTplEditor
		m.tplFocusBody = true
		m.tplNameInput.SetValue(t.Name)
		m.tplBodyInput.SetValue(t.Body)
		m.tplNameInput.Blur()
		m.tplBodyInput.Focus()
		return m, textarea.Blink
	case "d":
		if len(m.templates) == 0 {
			return m, nil
		}
		name := m.templates[m.tplIdx].Name
		c, base := m.client, m.ctx
		m.openConfirm("Delete Template?", "Delete template "+name+"?", "d", func() tea.Cmd {
			return func() tea.Msg {
				ctx, cancel := opContext(base)
				defer cancel()
				err := c.DeleteTemplate(ctx, name)
				return actionDoneMsg{toast: "Deleted template " + name, err: err, reloadTemplates: err == nil}
			}
		})
	}
	return m, nil
}

func (m *Model) handleTemplateEditorKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.Type {
	case tea.KeyEsc:
		m.closeModal(modalTplEditor)
		return m, nil
	case tea.KeyTab:
		m.tplFocusBody = !m.tplFocusBody
		if m.tplFocusBody {
			m.tplNameInput.Blur()
			m.tplBodyInput.Focus()
			return m, textarea.Blink
		}
		m.tplBodyInput.Blur()
		m.tplNameInput.Focus()
		return m, textinput.Blink
	case tea.KeyCtrlS:
		name := strings.TrimSpace(m.tplNameInput.Value())
		body := m.tplBodyInput.Value()
		if name == "" {
			return m, m.setToast("Template name is required", true)
		}
		c, base := m.client, m.ctx
		return m, func() tea.Msg {
			ctx, cancel := opContext(base)
			defer cancel()
			return templateSavedMsg{name: name, err: c.SaveTemplate(ctx, name, body)}
		}
	}
	var cmd tea.Cmd
	if m.tplFocusBody {
		m.tplBodyInput, cmd = m.tplBodyInput.Update(msg)
	} else {
		m.tplNameInput, cmd = m.tplNameInput.Update(msg)
	}
	return m, cmd
}
