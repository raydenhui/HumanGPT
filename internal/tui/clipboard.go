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
	clipboardGOOS           = runtime.GOOS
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

func clipboardToolsForOS(goos string) []clipTool {
	switch goos {
	case "windows":
		return []clipTool{
			{
				bin: "powershell",
				args: []string{
					"-NoProfile", "-NonInteractive", "-STA", "-Command",
					"[Console]::InputEncoding = [System.Text.Encoding]::UTF8; $t = [Console]::In.ReadToEnd(); if ($t.Length -gt 0) { Set-Clipboard -Value $t }",
				},
			},
			{bin: "clip"},
		}
	case "darwin":
		return []clipTool{
			{bin: "pbcopy"},
		}
	default:
		return []clipTool{
			{bin: "wl-copy"},
			{bin: "xclip", args: []string{"-selection", "clipboard"}},
			{bin: "xsel", args: []string{"--clipboard", "--input"}},
			{bin: "clip.exe"},
		}
	}
}

func writeClipboard(text string) error {
	for _, t := range clipboardToolsForOS(clipboardGOOS) {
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

func externalOpenCmd(goos, target string) (string, []string) {
	switch goos {
	case "darwin":
		return "open", []string{target}
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", target}
	default:
		return "xdg-open", []string{target}
	}
}

func launchExternal(target string) error {
	bin, args := externalOpenCmd(clipboardGOOS, target)
	return exec.Command(bin, args...).Start()
}
