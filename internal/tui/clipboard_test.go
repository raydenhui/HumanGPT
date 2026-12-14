package tui

import (
	"bytes"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestWriteClipboardOSC52FallbackAndNativeTool(t *testing.T) {
	origLook := execLookPath
	origRun := runPipeCmd
	origW := osc52Writer
	origGOOS := clipboardGOOS
	t.Cleanup(func() {
		execLookPath = origLook
		runPipeCmd = origRun
		osc52Writer = origW
		clipboardGOOS = origGOOS
	})

	// Fallback emits OSC 52 when no native tool is found.
	clipboardGOOS = "linux"
	execLookPath = func(string) (string, error) { return "", errors.New("not found") }
	var buf bytes.Buffer
	osc52Writer = &buf
	if err := writeClipboard("hello clip"); err != nil {
		t.Fatal(err)
	}
	wantB64 := base64.StdEncoding.EncodeToString([]byte("hello clip"))
	if !strings.Contains(buf.String(), "\x1b]52;c;"+wantB64+"\x07") {
		t.Fatalf("unexpected OSC52 output: %q", buf.String())
	}

	// Native tool wins when available on Linux.
	var gotBin, gotInput string
	var gotArgs []string
	execLookPath = func(name string) (string, error) {
		if name == "wl-copy" {
			return "/usr/bin/wl-copy", nil
		}
		return "", errors.New("missing")
	}
	runPipeCmd = func(name string, args []string, input string) error {
		gotBin, gotArgs, gotInput = name, args, input
		return nil
	}
	buf.Reset()
	if err := writeClipboard("native text"); err != nil {
		t.Fatal(err)
	}
	if gotBin != "wl-copy" || gotInput != "native text" || buf.Len() != 0 {
		t.Fatalf("bin=%q input=%q buf=%q", gotBin, gotInput, buf.String())
	}

	// Windows prefers PowerShell UTF-8 clipboard over clip.exe.
	clipboardGOOS = "windows"
	execLookPath = func(name string) (string, error) {
		if name == "powershell" || name == "clip" {
			return name, nil
		}
		return "", errors.New("missing")
	}
	if err := writeClipboard("你好 world"); err != nil {
		t.Fatal(err)
	}
	if gotBin != "powershell" || !slices.Contains(gotArgs, "-STA") || gotInput != "你好 world" {
		t.Fatalf("windows clipboard: bin=%q args=%v input=%q", gotBin, gotArgs, gotInput)
	}

	// macOS uses pbcopy.
	clipboardGOOS = "darwin"
	execLookPath = func(name string) (string, error) {
		if name == "pbcopy" {
			return "/usr/bin/pbcopy", nil
		}
		return "", errors.New("missing")
	}
	if err := writeClipboard("mac text"); err != nil {
		t.Fatal(err)
	}
	if gotBin != "pbcopy" || gotInput != "mac text" {
		t.Fatalf("darwin clipboard: bin=%q input=%q", gotBin, gotInput)
	}
}

func TestExternalOpenCmdByOS(t *testing.T) {
	url := "https://example.com/image?a=1&b=2"
	bin, args := externalOpenCmd("windows", url)
	if bin != "rundll32" || !slices.Equal(args, []string{"url.dll,FileProtocolHandler", url}) {
		t.Fatalf("windows open: bin=%q args=%v", bin, args)
	}
	bin, args = externalOpenCmd("darwin", url)
	if bin != "open" || !slices.Equal(args, []string{url}) {
		t.Fatalf("darwin open: bin=%q args=%v", bin, args)
	}
	bin, args = externalOpenCmd("linux", url)
	if bin != "xdg-open" || !slices.Equal(args, []string{url}) {
		t.Fatalf("linux open: bin=%q args=%v", bin, args)
	}
}
