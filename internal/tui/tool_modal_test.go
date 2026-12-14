package tui

import (
	"encoding/json"
	"io"
	"os"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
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

	tmp, err := os.CreateTemp("", "humangpt-ed-test-*.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = tmp.WriteString(`{"city":"Tokyo"}`)
	tmp.Close()

	_, cmd := h.m.Update(editorFinishedMsg{path: tmp.Name()})
	h.drive(cmd)
	if !h.m.toolModal.rawMode || h.m.toolModal.rawInput.Value() != `{"city":"Tokyo"}` {
		t.Fatalf("rawMode=%v val=%q", h.m.toolModal.rawMode, h.m.toolModal.rawInput.Value())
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
