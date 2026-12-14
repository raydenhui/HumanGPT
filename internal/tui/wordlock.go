// Package tui implements the Bubble Tea operator interface for HumanGPT.
package tui

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// LockWords splits any completed words (each followed by whitespace) from
// draft and returns them as deltas together with the remaining editable tail.
//
// As in the web UI's wordlock logic, each whitespace separator stays attached
// to the next word so single-character typing ("1 2 3") emits ["1", " 2"] with
// tail " 3", and multi-word pastes emit every completed word in order.
func LockWords(draft string) (deltas []string, tail string) {
	rem := draft
	for {
		delta, next, ok := lockOneWord(rem)
		if !ok {
			return deltas, rem
		}
		deltas = append(deltas, delta)
		rem = next
	}
}

func lockOneWord(s string) (delta, tail string, ok bool) {
	i := 0
	for i < len(s) {
		r, w := utf8.DecodeRuneInString(s[i:])
		if !unicode.IsSpace(r) {
			break
		}
		i += w
	}
	wordStart := i
	for i < len(s) {
		r, w := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) {
			break
		}
		i += w
	}
	wordEnd := i
	if wordEnd == wordStart {
		return "", s, false
	}
	wsEnd := i
	for wsEnd < len(s) {
		r, w := utf8.DecodeRuneInString(s[wsEnd:])
		if !unicode.IsSpace(r) {
			break
		}
		wsEnd += w
	}
	if wsEnd == wordEnd {
		// No trailing whitespace yet: keep the word editable.
		return "", s, false
	}
	return s[:wordEnd], s[wordEnd:], true
}

// FinishTail trims trailing whitespace from the final editable tail before
// submitting the answer.
func FinishTail(tail string) string {
	return strings.TrimRightFunc(tail, unicode.IsSpace)
}

// SimulateTyping feeds input rune-by-rune through LockWords and FinishTail,
// returning every emitted delta and the reconstructed full text.
func SimulateTyping(input string) (deltas []string, full string) {
	tail := ""
	for _, r := range input {
		var chunk []string
		chunk, tail = LockWords(tail + string(r))
		deltas = append(deltas, chunk...)
	}
	if end := FinishTail(tail); end != "" {
		deltas = append(deltas, end)
	}
	return deltas, strings.Join(deltas, "")
}
