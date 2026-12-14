package tui

import (
	"bytes"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func TestWriteClipboardOSC52FallbackAndNativeTool(t *testing.T) {
	origLook := execLookPath
	origRun := runPipeCmd
	origW := osc52Writer
	t.Cleanup(func() {
		execLookPath = origLook
		runPipeCmd = origRun
		osc52Writer = origW
	})

	// Fallback emits OSC 52 when no native tool is found.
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

	// Native tool wins when available.
	var gotBin, gotInput string
	execLookPath = func(name string) (string, error) {
		if name == "wl-copy" {
			return "/usr/bin/wl-copy", nil
		}
		return "", errors.New("missing")
	}
	runPipeCmd = func(name string, _ []string, input string) error {
		gotBin, gotInput = name, input
		return nil
	}
	buf.Reset()
	if err := writeClipboard("native text"); err != nil {
		t.Fatal(err)
	}
	if gotBin != "wl-copy" || gotInput != "native text" || buf.Len() != 0 {
		t.Fatalf("bin=%q input=%q buf=%q", gotBin, gotInput, buf.String())
	}
}
