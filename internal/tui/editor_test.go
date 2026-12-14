package tui

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSplitCommandLine(t *testing.T) {
	origStat := editorStat
	t.Cleanup(func() { editorStat = origStat })

	tmpDir := t.TempDir()
	spacedExe := filepath.Join(tmpDir, "My Editor", "nvim.exe")
	if err := os.MkdirAll(filepath.Dir(spacedExe), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spacedExe, []byte("exe"), 0o600); err != nil {
		t.Fatal(err)
	}

	if got := splitCommandLine(spacedExe); !slices.Equal(got, []string{spacedExe}) {
		t.Fatalf("unquoted path with spaces: got %#v, want %#v", got, []string{spacedExe})
	}

	quoted := `"C:\Program Files\Microsoft VS Code\bin\code.cmd" --wait --new-window`
	wantQuoted := []string{`C:\Program Files\Microsoft VS Code\bin\code.cmd`, "--wait", "--new-window"}
	if got := splitCommandLine(quoted); !slices.Equal(got, wantQuoted) {
		t.Fatalf("quoted command: got %#v, want %#v", got, wantQuoted)
	}

	single := `'/usr/local/bin/my editor' -w`
	wantSingle := []string{"/usr/local/bin/my editor", "-w"}
	if got := splitCommandLine(single); !slices.Equal(got, wantSingle) {
		t.Fatalf("single-quoted command: got %#v, want %#v", got, wantSingle)
	}
}

func TestResolveEditorPriorityAndOSFallbacks(t *testing.T) {
	noEnv := func(string) string { return "" }

	// VISUAL wins over EDITOR.
	bin, args, err := resolveEditor("windows", func(k string) string {
		switch k {
		case "VISUAL":
			return `"C:\Tools\code.cmd" --wait`
		case "EDITOR":
			return "notepad"
		}
		return ""
	}, func(string) (string, error) { return "", errors.New("unused") })
	if err != nil || bin != `C:\Tools\code.cmd` || !slices.Equal(args, []string{"--wait"}) {
		t.Fatalf("VISUAL override failed: bin=%q args=%v err=%v", bin, args, err)
	}

	// Windows fallback order: nvim -> vim -> nano -> edit -> code --wait -> notepad.
	var probed []string
	bin, args, err = resolveEditor("windows", noEnv, func(name string) (string, error) {
		probed = append(probed, name)
		if name == "code" {
			return `C:\VSCode\code.cmd`, nil
		}
		return "", errors.New("not found")
	})
	if err != nil || bin != `C:\VSCode\code.cmd` || !slices.Equal(args, []string{"--wait"}) {
		t.Fatalf("windows code fallback: bin=%q args=%v err=%v", bin, args, err)
	}
	wantProbed := []string{"nvim", "vim", "nano", "edit", "code"}
	if !slices.Equal(probed, wantProbed) {
		t.Fatalf("windows probe order: got %v, want %v", probed, wantProbed)
	}

	// Windows notepad fallback when others missing.
	bin, args, err = resolveEditor("windows", noEnv, func(name string) (string, error) {
		if name == "notepad" {
			return `C:\WINDOWS\system32\notepad.exe`, nil
		}
		return "", errors.New("not found")
	})
	if err != nil || bin != `C:\WINDOWS\system32\notepad.exe` || len(args) != 0 {
		t.Fatalf("windows notepad fallback: bin=%q args=%v err=%v", bin, args, err)
	}

	// macOS fallback order reaches open -W -t if CLI editors missing.
	probed = nil
	bin, args, err = resolveEditor("darwin", noEnv, func(name string) (string, error) {
		probed = append(probed, name)
		if name == "open" {
			return "/usr/bin/open", nil
		}
		return "", errors.New("not found")
	})
	if err != nil || bin != "/usr/bin/open" || !slices.Equal(args, []string{"-W", "-t"}) {
		t.Fatalf("darwin fallback: bin=%q args=%v err=%v", bin, args, err)
	}
	if !slices.Equal(probed, []string{"nvim", "vim", "nano", "vi", "code", "open"}) {
		t.Fatalf("darwin probe order: %v", probed)
	}

	// Linux fallback order reaches sensible-editor first.
	probed = nil
	bin, args, err = resolveEditor("linux", noEnv, func(name string) (string, error) {
		probed = append(probed, name)
		if name == "nano" {
			return "/usr/bin/nano", nil
		}
		return "", errors.New("not found")
	})
	if err != nil || bin != "/usr/bin/nano" || len(args) != 0 {
		t.Fatalf("linux fallback: bin=%q args=%v err=%v", bin, args, err)
	}
	if !slices.Equal(probed, []string{"sensible-editor", "nvim", "vim", "nano"}) {
		t.Fatalf("linux probe order: %v", probed)
	}

	// Missing editor error messages are OS-aware.
	noneFound := func(string) (string, error) { return "", errors.New("not found") }
	if _, _, err := resolveEditor("windows", noEnv, noneFound); err == nil || !strings.Contains(err.Error(), "install nvim/code") {
		t.Fatalf("expected windows error hint, got %v", err)
	}
	if _, _, err := resolveEditor("linux", noEnv, noneFound); err == nil || !strings.Contains(err.Error(), "$EDITOR") {
		t.Fatalf("expected unix error hint, got %v", err)
	}
}
