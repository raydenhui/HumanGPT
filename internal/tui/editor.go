package tui

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"unicode"
)

var (
	editorGOOS     = runtime.GOOS
	editorLookPath = exec.LookPath
	editorStat     = os.Stat
)

type editorCandidate struct {
	bin  string
	args []string
}

func editorCandidatesForOS(goos string) []editorCandidate {
	switch goos {
	case "windows":
		return []editorCandidate{
			{bin: "nvim"},
			{bin: "vim"},
			{bin: "nano"},
			{bin: "edit"},
			{bin: "code", args: []string{"--wait"}},
			{bin: "notepad"},
		}
	case "darwin":
		return []editorCandidate{
			{bin: "nvim"},
			{bin: "vim"},
			{bin: "nano"},
			{bin: "vi"},
			{bin: "code", args: []string{"--wait"}},
			{bin: "open", args: []string{"-W", "-t"}},
		}
	default:
		return []editorCandidate{
			{bin: "sensible-editor"},
			{bin: "nvim"},
			{bin: "vim"},
			{bin: "nano"},
			{bin: "vi"},
			{bin: "code", args: []string{"--wait"}},
		}
	}
}

func resolveEditor(goos string, getenv func(string) string, lookPath func(string) (string, error)) (string, []string, error) {
	for _, key := range []string{"VISUAL", "EDITOR"} {
		if raw := strings.TrimSpace(getenv(key)); raw != "" {
			parts := splitCommandLine(raw)
			if len(parts) > 0 {
				return parts[0], parts[1:], nil
			}
		}
	}
	for _, c := range editorCandidatesForOS(goos) {
		if path, err := lookPath(c.bin); err == nil && path != "" {
			return path, append([]string(nil), c.args...), nil
		}
	}
	if goos == "windows" {
		return "", nil, errors.New("no editor found (install nvim/code or set EDITOR)")
	}
	return "", nil, errors.New("no editor found (set $EDITOR or $VISUAL)")
}

// splitCommandLine splits an editor command string into executable and flags
// while preserving quoted paths with spaces and Windows backslashes.
func splitCommandLine(input string) []string {
	input = strings.TrimSpace(input)
	if input == "" {
		return nil
	}
	if !strings.ContainsAny(input, "\"'") {
		if info, err := editorStat(input); err == nil && !info.IsDir() {
			return []string{input}
		}
	}

	var args []string
	var cur strings.Builder
	inToken := false
	var quote rune

	for i := 0; i < len(input); {
		r := rune(input[i])
		if quote != 0 {
			if r == quote {
				quote = 0
				i++
				continue
			}
			if quote == '"' && r == '\\' && i+1 < len(input) && input[i+1] == '"' {
				cur.WriteByte('"')
				inToken = true
				i += 2
				continue
			}
			cur.WriteRune(r)
			inToken = true
			i += len(string(r))
			continue
		}
		if r == '"' || r == '\'' {
			quote = r
			inToken = true
			i++
			continue
		}
		if unicode.IsSpace(r) {
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
			i += len(string(r))
			continue
		}
		cur.WriteRune(r)
		inToken = true
		i += len(string(r))
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}
