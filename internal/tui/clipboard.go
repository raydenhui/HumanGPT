package tui

import (
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

var (
	copyClipboard           = writeClipboard
	openExternal            = launchExternal
	ringBell                = func() { _, _ = io.WriteString(os.Stdout, "\a") }
	osc52Writer   io.Writer = os.Stdout
	execLookPath            = exec.LookPath
	runPipeCmd              = runCmdStdin
)

func runCmdStdin(name string, args []string, input string) error {
	cmd := exec.Command(name, args...)
	cmd.Stdin = strings.NewReader(input)
	return cmd.Run()
}

type clipTool struct {
	bin  string
	args []string
}

func writeClipboard(text string) error {
	tools := []clipTool{
		{bin: "pbcopy"},
		{bin: "wl-copy"},
		{bin: "xclip", args: []string{"-selection", "clipboard"}},
		{bin: "xsel", args: []string{"--clipboard", "--input"}},
		{bin: "clip"},
	}
	for _, t := range tools {
		if _, err := execLookPath(t.bin); err == nil {
			if err := runPipeCmd(t.bin, t.args, text); err == nil {
				return nil
			}
		}
	}
	// Fallback to OSC 52 escape sequence for SSH / modern terminals.
	encoded := base64.StdEncoding.EncodeToString([]byte(text))
	_, err := fmt.Fprintf(osc52Writer, "\x1b]52;c;%s\x07", encoded)
	return err
}

func launchExternal(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("cmd", "/c", "start", "", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}
