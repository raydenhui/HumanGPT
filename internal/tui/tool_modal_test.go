package tui

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/raydenhui/HumanGPT/internal/openai"
)

const weatherToolsBody = `{
	"model": "human-gpt",
	"messages": [{"role": "user", "content": "Weather and flight?"}],
	"tools": [
		{
			"type": "function",
			"function": {
				"name": "get_weather",
				"description": "Get current weather",
				"parameters": {
					"type": "object",
					"required": ["city"],
					"properties": {
						"city": {"type": "string", "description": "City name"},
						"unit": {"type": "string", "enum": ["celsius", "fahrenheit"]}
					}
				}
			}
		},
		{
			"type": "function",
			"function": {
				"name": "book_flight",
				"description": "Book a flight",
				"parameters": {
					"type": "object",
					"required": ["to"],
					"properties": {
						"to": {"type": "string"}
					}
				}
			}
		}
	]
}`

func TestToolChoiceNoneBlocksModal(t *testing.T) {
	h := newTUIHarness(t)
	h.park("/v1/chat/completions", `{
		"model": "human-gpt",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [{"type": "function", "function": {"name": "ping", "parameters": {"type": "object"}}}],
		"tool_choice": "none"
	}`)
	h.drive(h.m.Init())

	h.sendKey(keyChar("t"))
	if h.m.toolModal.open {
		t.Fatal("tool modal should not open when tool_choice is none")
	}
	if !h.m.toastIsErr || !strings.Contains(h.m.toast, "none") {
		t.Fatalf("toast=%q isErr=%v", h.m.toast, h.m.toastIsErr)
	}
}

func TestToolChoiceRequiredAndForcedPreselect(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/chat/completions", `{
		"model": "human-gpt",
		"messages": [{"role": "user", "content": "weather"}],
		"tools": [
			{"type": "function", "function": {"name": "ping", "parameters": {"type": "object"}}},
			{"type": "function", "function": {"name": "get_weather", "parameters": {"type": "object", "required": ["city"], "properties": {"city": {"type": "string"}}}}}
		],
		"tool_choice": {"type": "function", "function": {"name": "get_weather"}}
	}`)
	h.drive(h.m.Init())

	// Plain text submit must be blocked when tool_choice forces a tool.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendRunes("just text")
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if !h.m.toastIsErr || !strings.Contains(h.m.toast, "Tool call required") {
		t.Fatalf("expected required toast, got %q (err=%v)", h.m.toast, h.m.toastIsErr)
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})

	// Opening tool modal preselects the forced tool.
	h.sendKey(keyChar("t"))
	if !h.m.toolModal.open || h.m.toolModal.pickerIdx != 1 {
		t.Fatalf("open=%v pickerIdx=%d", h.m.toolModal.open, h.m.toolModal.pickerIdx)
	}
	if !strings.Contains(h.m.View(), "[forced]") {
		t.Fatalf("expected [forced] in view:\n%s", h.m.View())
	}

	// Quick-generate and submit.
	h.sendKey(keyChar("g"))
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})

	resp := <-ch
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), `"get_weather"`) || !strings.Contains(string(raw), `Paris`) {
		t.Fatalf("status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestToolSchemaFormGenerateValidateAndSubmit(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/chat/completions", weatherToolsBody)
	h.drive(h.m.Init())

	h.sendKey(keyChar("t"))
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	if h.m.toolModal.step != toolStepForm || h.m.toolModal.rawMode {
		t.Fatalf("expected form mode, step=%d raw=%v", h.m.toolModal.step, h.m.toolModal.rawMode)
	}

	// Empty required "city" fails validation inline on Ctrl+S.
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if !h.m.toolModal.open || len(h.m.toolModal.validationErrs) == 0 {
		t.Fatalf("expected inline validation errors, open=%v errs=%v", h.m.toolModal.open, h.m.toolModal.validationErrs)
	}
	if !strings.Contains(h.m.View(), "required field missing") {
		t.Fatalf("expected inline error in view:\n%s", h.m.View())
	}

	// Ctrl+J toggles to raw JSON, invalid JSON blocks, then Ctrl+G generates valid JSON.
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlJ})
	if !h.m.toolModal.rawMode {
		t.Fatal("expected rawMode=true")
	}
	h.m.toolModal.rawInput.SetValue(`{"city": 123}`)
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if len(h.m.toolModal.validationErrs) == 0 || !strings.Contains(h.m.toolModal.validationErrs[0], "must be string") {
		t.Fatalf("expected type error, got %v", h.m.toolModal.validationErrs)
	}

	// Switch back to form mode cleanly after fixing to an object, cycle enum, and generate.
	h.m.toolModal.rawInput.SetValue(`{"city": "Lyon", "unit": "celsius"}`)
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlJ})
	if h.m.toolModal.rawMode {
		t.Fatal("expected back in form mode")
	}
	// Move to "unit" field and cycle enum from celsius -> fahrenheit.
	h.sendKey(tea.KeyMsg{Type: tea.KeyTab})
	h.sendKey(tea.KeyMsg{Type: tea.KeyRight})
	if got := h.m.toolModal.fieldInputs[1].Value(); got != "fahrenheit" {
		t.Fatalf("enum cycle got %q", got)
	}

	// Ctrl+G auto-generates valid values; Ctrl+S sends!
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlG})
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})

	resp := <-ch
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	choice := doc["choices"].([]any)[0].(map[string]any)
	calls := choice["message"].(map[string]any)["tool_calls"].([]any)
	if resp.StatusCode != 200 || choice["finish_reason"] != "tool_calls" || len(calls) != 1 {
		t.Fatalf("unexpected response: %d %s", resp.StatusCode, raw)
	}
	fn := calls[0].(map[string]any)["function"].(map[string]any)
	if fn["name"] != "get_weather" || !strings.Contains(fn["arguments"].(string), "Paris") {
		t.Fatalf("fn=%v", fn)
	}
}

func TestParallelToolCallsOnResponses(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/responses", `{
		"model": "human-gpt",
		"input": "Weather in Paris and book flight to Tokyo",
		"tools": [
			{"type": "function", "name": "get_weather", "parameters": {"type": "object", "required": ["city"], "properties": {"city": {"type": "string"}}}},
			{"type": "function", "name": "book_flight", "parameters": {"type": "object", "required": ["to"], "properties": {"to": {"type": "string"}}}}
		]
	}`)
	h.drive(h.m.Init())

	// Open picker, enter form on get_weather, generate, stage with Ctrl+A.
	h.sendKey(keyChar("t"))
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlG})
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlA})
	if !h.m.toolModal.open || h.m.toolModal.step != toolStepPicker || len(h.m.stagedCalls[h.m.toolModal.requestID]) != 1 {
		t.Fatalf("expected 1 staged call back in picker: open=%v step=%d", h.m.toolModal.open, h.m.toolModal.step)
	}

	// Move to second tool, quick-generate with g, submit both with Ctrl+S.
	h.sendKey(keyChar("j"))
	h.sendKey(keyChar("g"))
	if len(h.m.stagedCalls[h.m.toolModal.requestID]) != 2 {
		t.Fatalf("expected 2 staged calls")
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})

	resp := <-ch
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	out := doc["output"].([]any)
	if resp.StatusCode != 200 || len(out) != 2 {
		t.Fatalf("status=%d body=%s", resp.StatusCode, raw)
	}
	if out[0].(map[string]any)["name"] != "get_weather" || out[1].(map[string]any)["name"] != "book_flight" {
		t.Fatalf("output=%v", out)
	}
}

func TestToolResultContextFormatting(t *testing.T) {
	h := newTUIHarness(t)
	h.park("/v1/chat/completions", `{
		"model": "human-gpt",
		"messages": [
			{"role": "user", "content": "Weather in Paris?"},
			{"role": "assistant", "content": null, "tool_calls": [{"id": "call_w1", "type": "function", "function": {"name": "get_weather", "arguments": "{\"city\":\"Paris\"}"}}]},
			{"role": "tool", "tool_call_id": "call_w1", "content": "{\"temp\":22,\"condition\":\"sunny\"}"}
		]
	}`)
	h.drive(h.m.Init())

	view := h.m.View()
	if !strings.Contains(view, "<- get_weather") || !strings.Contains(view, `"condition": "sunny"`) {
		t.Fatalf("expected formatted tool output with function name in view:\n%s", view)
	}
}

func TestStructuredOutputValidationAndSkeleton(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/chat/completions", `{
		"model": "human-gpt",
		"messages": [{"role": "user", "content": "Return weather JSON"}],
		"response_format": {
			"type": "json_schema",
			"json_schema": {
				"name": "weather_out",
				"strict": true,
				"schema": {
					"type": "object",
					"required": ["city", "temp_c"],
					"properties": {
						"city": {"type": "string"},
						"temp_c": {"type": "integer"}
					}
				}
			}
		}
	}`)
	h.drive(h.m.Init())

	if !strings.Contains(h.m.View(), "response_format: json_schema (weather_out)") {
		t.Fatalf("expected response_format badge in view:\n%s", h.m.View())
	}

	// Non-JSON reply is blocked.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendRunes("not json")
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	if !h.m.toastIsErr || !strings.Contains(h.m.toast, "Schema error") {
		t.Fatalf("expected schema error toast, got %q", h.m.toast)
	}

	// Exit composer, press G to generate valid JSON skeleton, then Ctrl+S to send.
	h.sendKey(tea.KeyMsg{Type: tea.KeyEsc})
	h.sendKey(keyChar("G"))
	if !h.m.composing || !json.Valid([]byte(h.m.composer.Value())) {
		t.Fatalf("expected valid JSON skeleton in composer, got %q", h.m.composer.Value())
	}
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})

	resp := <-ch
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.Contains(string(raw), "Paris") {
		t.Fatalf("status=%d body=%s", resp.StatusCode, raw)
	}
}

func TestExternalEditorMissingAndLoaded(t *testing.T) {
	origGOOS := editorGOOS
	origLook := editorLookPath
	t.Cleanup(func() {
		editorGOOS = origGOOS
		editorLookPath = origLook
	})
	editorGOOS = "linux"
	editorLookPath = func(string) (string, error) { return "", errors.New("not found") }

	h := newTUIHarness(t)
	h.park("/v1/chat/completions", weatherToolsBody)
	h.drive(h.m.Init())

	t.Setenv("EDITOR", "")
	t.Setenv("VISUAL", "")
	h.sendKey(keyChar("t"))
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlE})
	if !h.m.toastIsErr || !strings.Contains(h.m.toast, "$EDITOR") {
		t.Fatalf("expected $EDITOR hint, got %q", h.m.toast)
	}

	// Verify currentToolEditorJSON includes all fields (required empty "", optional typed or null).
	editorJSON := h.m.currentToolEditorJSON()
	var skel map[string]any
	if err := json.Unmarshal([]byte(editorJSON), &skel); err != nil {
		t.Fatalf("currentToolEditorJSON invalid JSON: %v\n%s", err, editorJSON)
	}
	if v, ok := skel["city"]; !ok || v != "" {
		t.Fatalf("expected required empty city=\"\", got ok=%v val=%#v", ok, v)
	}
	if skel["unit"] != "celsius" {
		t.Fatalf("expected unit=celsius, got %#v", skel["unit"])
	}

	// Returning from editor in form mode syncs valid schema keys back to form fields.
	tmpForm, err := os.CreateTemp("", "humangpt-ed-form-*.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = tmpForm.WriteString(`{"city":"Tokyo","unit":null}`)
	tmpForm.Close()
	_, cmd := h.m.Update(editorFinishedMsg{path: tmpForm.Name(), fromForm: true})
	h.drive(cmd)
	if h.m.toolModal.rawMode {
		t.Fatal("expected form mode preserved after editor sync")
	}
	if got := h.m.toolModal.fieldInputs[0].Value(); got != "Tokyo" {
		t.Fatalf("city=%q, want Tokyo", got)
	}
	if got := h.m.toolModal.fieldInputs[1].Value(); got != "" {
		t.Fatalf("unit=%q, want empty after optional null", got)
	}

	// Returning from raw mode (or with extra keys) loads into raw JSON mode.
	tmpRaw, err := os.CreateTemp("", "humangpt-ed-raw-*.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = tmpRaw.WriteString(`{"city":"Osaka"}`)
	tmpRaw.Close()
	_, cmd = h.m.Update(editorFinishedMsg{path: tmpRaw.Name(), fromForm: false})
	h.drive(cmd)
	if !h.m.toolModal.rawMode || h.m.toolModal.rawInput.Value() != `{"city":"Osaka"}` {
		t.Fatalf("rawMode=%v val=%q", h.m.toolModal.rawMode, h.m.toolModal.rawInput.Value())
	}
}

func TestToolFormMultilineWrapNavigationAndResize(t *testing.T) {
	h := newTUIHarness(t)
	body := `{
		"model": "human-gpt",
		"messages": [{"role": "user", "content": "Run command"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "run_cmd",
				"description": "Execute a shell command",
				"parameters": {
					"type": "object",
					"required": ["command"],
					"properties": {
						"command": {"type": "string", "description": "Shell command"},
						"cwd": {"type": "string", "description": "Working directory"},
						"timeout": {"type": "integer", "description": "Timeout seconds"}
					}
				}
			}
		}]
	}`
	ch := h.park("/v1/chat/completions", body)
	defer func() {
		if h.m.selectedItem() != nil {
			_ = h.c.Discard(t.Context(), h.m.selectedItem().ID)
			(<-ch).Body.Close()
		}
	}()
	h.drive(h.m.Init())

	h.sendKey(keyChar("t"))
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})

	// Type a long multiline string into command (field 0): Enter inserts newline in string fields.
	longLine := "echo first line with enough words to wrap across multiple visual rows in the tool form"
	h.sendRunes(longLine)
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendRunes("echo second line")

	if !strings.Contains(h.m.toolModal.fieldInputs[0].Value(), "\n") {
		t.Fatalf("expected Enter to insert newline in string field, got %q", h.m.toolModal.fieldInputs[0].Value())
	}
	view := h.m.View()
	if !strings.Contains(view, "echo second line") {
		t.Fatalf("expected multiline command visible in form view:\n%s", view)
	}

	// Up key inside multiline field moves up within the field rather than jumping away immediately.
	h.sendKey(tea.KeyMsg{Type: tea.KeyUp})
	if h.m.toolModal.fieldIdx != 0 {
		t.Fatalf("expected Up from line 1 to stay on field 0, got fieldIdx=%d", h.m.toolModal.fieldIdx)
	}

	// Navigating down past the last line moves to the next field (cwd).
	h.sendKey(tea.KeyMsg{Type: tea.KeyDown})
	h.sendKey(tea.KeyMsg{Type: tea.KeyDown})
	if h.m.toolModal.fieldIdx != 1 {
		t.Fatalf("expected Down from bottom of field 0 to move to field 1, got %d", h.m.toolModal.fieldIdx)
	}

	// Resizing updates textarea widths and stays within terminal bounds at 80x24 and 120x34.
	wBefore := h.m.toolModal.fieldInputs[0].Width()
	_, _ = h.m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	if h.m.toolModal.fieldInputs[0].Width() >= wBefore {
		t.Fatalf("expected form field width to shrink on 80x24: before=%d after=%d", wBefore, h.m.toolModal.fieldInputs[0].Width())
	}
	if gotH := lipgloss.Height(h.m.View()); gotH > 24 {
		t.Fatalf("form overflowed 80x24: got %d lines", gotH)
	}
	_, _ = h.m.Update(tea.WindowSizeMsg{Width: 120, Height: 34})
	if gotH := lipgloss.Height(h.m.View()); gotH > 34 {
		t.Fatalf("form overflowed 120x34: got %d lines", gotH)
	}
}

func TestToolFormToRawIncludesAllFieldsAndStripsOptionalNulls(t *testing.T) {
	h := newTUIHarness(t)
	ch := h.park("/v1/chat/completions", `{
		"model": "human-gpt",
		"messages": [{"role": "user", "content": "Search"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "search_files",
				"parameters": {
					"type": "object",
					"required": ["query"],
					"properties": {
						"query": {"type": "string"},
						"dir": {"type": "string"},
						"limit": {"type": "integer"}
					}
				}
			}
		}]
	}`)
	h.drive(h.m.Init())

	h.sendKey(keyChar("t"))
	h.sendKey(tea.KeyMsg{Type: tea.KeyEnter})
	h.sendRunes("main")

	// Ctrl+J converts form to raw JSON showing required + optional null attributes.
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlJ})
	rawVal := h.m.toolModal.rawInput.Value()
	var doc map[string]any
	if err := json.Unmarshal([]byte(rawVal), &doc); err != nil {
		t.Fatalf("invalid raw JSON: %v\n%s", err, rawVal)
	}
	if doc["query"] != "main" {
		t.Fatalf("query=%#v", doc["query"])
	}
	if v, ok := doc["dir"]; !ok || v != nil {
		t.Fatalf("expected dir=null in raw JSON, got ok=%v v=%#v", ok, v)
	}
	if v, ok := doc["limit"]; !ok || v != nil {
		t.Fatalf("expected limit=null in raw JSON, got ok=%v v=%#v", ok, v)
	}

	// Submitting raw JSON drops untouched optional nulls so schema validation passes.
	h.sendKey(tea.KeyMsg{Type: tea.KeyCtrlS})
	resp := <-ch
	defer resp.Body.Close()
	rawResp, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 {
		t.Fatalf("expected 200 after stripping optional nulls, got %d: %s", resp.StatusCode, rawResp)
	}
	if strings.Contains(string(rawResp), `"limit":null`) || strings.Contains(string(rawResp), `"dir":null`) {
		t.Fatalf("expected optional nulls stripped from tool arguments: %s", rawResp)
	}
}

func TestToolModalPickerEmptyAndSubmitHint(t *testing.T) {
	h := newTUIHarness(t)
	h.park("/v1/chat/completions", `{"model":"human-gpt","messages":[{"role":"user","content":"hi"}]}`)
	h.drive(h.m.Init())

	h.sendKey(keyChar("t"))
	if h.m.toolModal.open || !strings.Contains(h.m.toast, "No tools offered") {
		t.Fatalf("expected no tools toast, open=%v toast=%q", h.m.toolModal.open, h.m.toast)
	}
	_ = openai.ToolChoiceAuto
}
