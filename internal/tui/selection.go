package tui

import (
	"math"
	"strings"
	"unicode/utf8"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type selTarget int

const (
	selNone selTarget = iota
	selDetail
	selToolDesc
)

type textPos struct {
	line int
	col  int
}

type textSelection struct {
	target   selTarget
	dragging bool
	anchor   textPos
	focus    textPos
}

func (s textSelection) active() bool {
	return s.target != selNone && s.anchor != s.focus
}

func (s textSelection) bounds() (start, end textPos) {
	if s.anchor.line < s.focus.line || (s.anchor.line == s.focus.line && s.anchor.col <= s.focus.col) {
		return s.anchor, s.focus
	}
	return s.focus, s.anchor
}

func (s *textSelection) clear() {
	*s = textSelection{}
}

func lineSelectionCols(lineIdx int, start, end textPos) (c0, c1 int, ok bool) {
	if lineIdx < start.line || lineIdx > end.line {
		return 0, 0, false
	}
	if start.line == end.line {
		if start.col >= end.col {
			return 0, 0, false
		}
		return start.col, end.col, true
	}
	switch lineIdx {
	case start.line:
		return start.col, math.MaxInt, true
	case end.line:
		return 0, end.col, end.col > 0
	default:
		return 0, math.MaxInt, true
	}
}

func extractSelectedText(content string, start, end textPos) string {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || start.line >= len(lines) || end.line < 0 {
		return ""
	}
	from := max(0, start.line)
	to := min(len(lines)-1, end.line)

	var out []string
	for i := from; i <= to; i++ {
		c0, c1, ok := lineSelectionCols(i, start, end)
		if !ok {
			if i > from && i < to {
				out = append(out, "")
			} else if i == from && start.line < end.line {
				out = append(out, "")
			}
			continue
		}
		plain := ansi.Strip(lines[i])
		var lineBuf strings.Builder
		col := 0
		for _, r := range plain {
			rw := max(1, lipgloss.Width(string(r)))
			if col < c1 && col+rw > c0 {
				lineBuf.WriteRune(r)
			}
			col += rw
			if col >= c1 {
				break
			}
		}
		out = append(out, lineBuf.String())
	}
	return strings.Join(out, "\n")
}

func applyTextSelection(content string, start, end textPos, hlStyle lipgloss.Style) string {
	lines := strings.Split(content, "\n")
	if len(lines) == 0 || start.line >= len(lines) || end.line < 0 {
		return content
	}
	from := max(0, start.line)
	to := min(len(lines)-1, end.line)

	for i := from; i <= to; i++ {
		c0, c1, ok := lineSelectionCols(i, start, end)
		if !ok {
			continue
		}
		lines[i] = highlightLineRange(lines[i], c0, c1, hlStyle)
	}
	return strings.Join(lines, "\n")
}

func highlightLineRange(line string, c0, c1 int, hlStyle lipgloss.Style) string {
	if line == "" {
		return hlStyle.Render(" ")
	}
	var out strings.Builder
	var selBuf strings.Builder
	var activeSGR string
	inSel := false
	col := 0

	flushSel := func() {
		if !inSel {
			return
		}
		out.WriteString("\x1b[0m")
		out.WriteString(hlStyle.Render(selBuf.String()))
		out.WriteString("\x1b[0m")
		if activeSGR != "" {
			out.WriteString(activeSGR)
		}
		selBuf.Reset()
		inSel = false
	}

	for i := 0; i < len(line); {
		if line[i] == '\x1b' && i+1 < len(line) && line[i+1] == '[' {
			j := i + 2
			for j < len(line) && (line[j] < '@' || line[j] > '~') {
				j++
			}
			if j < len(line) {
				finalByte := line[j]
				seq := line[i : j+1]
				if finalByte == 'm' {
					params := line[i+2 : j]
					if params == "" || params == "0" {
						activeSGR = ""
					} else {
						activeSGR += seq
					}
				}
				if !inSel {
					out.WriteString(seq)
				}
				i = j + 1
				continue
			}
		}

		r, size := utf8.DecodeRuneInString(line[i:])
		rw := max(1, lipgloss.Width(string(r)))
		wantSel := col < c1 && col+rw > c0
		if wantSel && !inSel {
			inSel = true
		} else if !wantSel && inSel {
			flushSel()
		}
		if inSel {
			selBuf.WriteRune(r)
		} else {
			out.WriteRune(r)
		}
		col += rw
		i += size
	}
	flushSel()
	return out.String()
}
