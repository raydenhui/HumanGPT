package rules

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/raydenhui/HumanGPT/internal/openai"
)

func chatReq(model, user string, tools []openai.Tool, choice any) *openai.Request {
	return &openai.Request{
		Endpoint: openai.EndpointChat,
		Model:    model,
		Summary: openai.Summary{
			Messages:   []openai.Message{{Role: "user", Text: user}},
			Tools:      tools,
			ToolChoice: choice,
		},
	}
}

func TestParseValidationErrors(t *testing.T) {
	badYAML := []string{
		"unmatched: drop\nrules: []\n",
		"rules:\n  - name: bad\n    mode: maybe\n    reply:\n      text: hi\n",
		"rules:\n  - name: bad\n    match:\n      user_regex: '([unclosed'\n    reply:\n      text: hi\n",
		"rules:\n  - name: empty\n",
		"rules:\n  - name: both\n    reply:\n      text: hi\n    error:\n      status: 500\n",
		"rules:\n  - name: no_tool_name\n    tool_call:\n      auto_args: true\n",
		"unknown_top_key: true\n",
	}
	for _, y := range badYAML {
		if _, err := Parse([]byte(y)); err == nil {
			t.Errorf("expected error for:\n%s", y)
		}
	}
}

func TestMatchReplyTemplateCapturesAndSuggest(t *testing.T) {
	e, err := Parse([]byte(`
unmatched: default
default_reply: "fallback"
rules:
  - name: greet
    mode: auto
    delay_ms: 15
    match:
      endpoint: /v1/chat/completions
      model: "gpt-4*"
      user_regex: "(?i)hello ([a-z]+)"
    reply:
      text: "Hi {{match.1}} on {{model}} (said: {{last_user}})"
  - name: hint
    mode: suggest
    match:
      user_regex: "help"
    reply:
      text: "Try restarting."
`))
	if err != nil {
		t.Fatal(err)
	}
	if e.UnmatchedMode() != UnmatchedDefault || e.DefaultReply() != "fallback" || e.RuleCount() != 2 || e.AutoCount() != 1 {
		t.Fatalf("meta mismatch: %s %s %d %d", e.UnmatchedMode(), e.DefaultReply(), e.RuleCount(), e.AutoCount())
	}

	res := e.Match(chatReq("gpt-4o", "Hello Alice", nil, nil))
	if res == nil || res.Mode != ModeAuto || res.DelayMS != 15 ||
		res.Answer.Text != "Hi Alice on gpt-4o (said: Hello Alice)" {
		t.Fatalf("res=%+v", res)
	}

	sug := e.Match(chatReq("human-gpt", "need help", nil, nil))
	if sug == nil || sug.Mode != ModeSuggest || sug.Suggestion == nil || sug.Suggestion.Text != "Try restarting." {
		t.Fatalf("sug=%+v", sug)
	}

	if none := e.Match(chatReq("human-gpt", "unrelated", nil, nil)); none != nil {
		t.Fatalf("expected nil match, got %+v", none)
	}
}

func TestMatchToolAutoArgsParallelAndError(t *testing.T) {
	e, err := Parse([]byte(`
rules:
  - name: weather_auto
    match:
      has_tool: get_weather
      tool_choice: required
      user_regex: "weather in ([A-Za-z]+)"
    tool_call:
      name: get_weather
      auto_args: true
  - name: multi_tool
    match:
      tool_choice: specific:book_flight
    tool_calls:
      - name: book_flight
        arguments:
          to: "{{last_user}}"
  - name: rate_limit
    match:
      user_regex: "429"
    error:
      status: 429
      code: rate_limit_exceeded
      message: "slow down {{model}}"
      retry_after_s: 3
`))
	if err != nil {
		t.Fatal(err)
	}

	tools := []openai.Tool{{
		Name:       "get_weather",
		Parameters: json.RawMessage(`{"type":"object","required":["city"],"properties":{"city":{"type":"string"}}}`),
	}}
	res := e.Match(chatReq("human-gpt", "weather in Lyon", tools, "required"))
	if res == nil || len(res.Answer.ToolCalls) != 1 || res.Answer.ToolCalls[0].Name != "get_weather" ||
		!strings.Contains(res.Answer.ToolCalls[0].Arguments, "Paris") {
		t.Fatalf("auto_args=%+v", res)
	}

	res2 := e.Match(chatReq("human-gpt", "Tokyo", nil, map[string]any{"type": "function", "name": "book_flight"}))
	if res2 == nil || len(res2.Answer.ToolCalls) != 1 || res2.Answer.ToolCalls[0].Arguments != `{"to":"Tokyo"}` {
		t.Fatalf("specific=%+v", res2)
	}

	res3 := e.Match(chatReq("human-gpt", "trigger 429", nil, nil))
	if res3 == nil || res3.Error == nil || res3.Error.Status != 429 || res3.Error.RetryAfterS != 3 ||
		res3.Error.Message != "slow down human-gpt" {
		t.Fatalf("error=%+v", res3)
	}
}

func TestCheckFile(t *testing.T) {
	p := filepath.Join(t.TempDir(), "rules.yaml")
	_ = os.WriteFile(p, []byte("rules:\n  - name: ok\n    reply:\n      text: yes\n"), 0o600)
	if err := Check(p); err != nil {
		t.Fatal(err)
	}
}

func TestMultiTurnMatchersOnceAndAutoJSON(t *testing.T) {
	e, err := Parse([]byte(`
rules:
  - name: first_only
    once: true
    mode: auto
    match:
      turn: 1
      system_regex: "helpful"
      user_regex: "^start"
    reply:
      text: "first turn reply"
  - name: after_tool
    mode: auto
    match:
      last_role: tool
      tool_result_regex: "temp.*22"
      min_messages: 2
      max_messages: 5
    reply:
      text: "Observed: {{last_tool_result}}"
  - name: image_check
    mode: auto
    match:
      has_images: true
    reply:
      text: "saw image"
  - name: auto_json_rule
    mode: auto
    match:
      user_regex: "^json please"
    reply:
      auto_json: true
`))
	if err != nil {
		t.Fatal(err)
	}

	req1 := &openai.Request{
		Endpoint: openai.EndpointChat,
		Model:    "human-gpt",
		Summary: openai.Summary{
			Messages: []openai.Message{
				{Role: "system", Text: "You are a helpful bot."},
				{Role: "user", Text: "start conversation"},
			},
		},
	}
	// MatchSuggest must not consume once rule.
	if sug := e.MatchSuggest(req1); sug == nil || sug.RuleName != "first_only" {
		t.Fatalf("expected MatchSuggest hit on first_only, got %+v", sug)
	}
	if res := e.Match(req1); res == nil || res.RuleName != "first_only" || res.Answer.Text != "first turn reply" {
		t.Fatalf("expected first Match hit, got %+v", res)
	}
	if res := e.Match(req1); res != nil {
		t.Fatalf("expected once rule exhausted on second Match, got %+v", res)
	}
	e.Reset()
	if res := e.Match(req1); res == nil || res.RuleName != "first_only" {
		t.Fatalf("expected once rule reusable after Reset, got %+v", res)
	}

	// Tool result matcher + {{last_tool_result}} template variable.
	reqTool := &openai.Request{
		Endpoint: openai.EndpointChat,
		Model:    "human-gpt",
		Summary: openai.Summary{
			Messages: []openai.Message{
				{Role: "user", Text: "weather?"},
				{Role: "assistant", ToolCalls: []openai.ToolCall{{ID: "c1", Name: "get_weather", Arguments: "{}"}}},
				{Role: "tool", ToolCallID: "c1", Text: `{"temp":22,"sky":"clear"}`},
			},
		},
	}
	resTool := e.Match(reqTool)
	if resTool == nil || resTool.RuleName != "after_tool" || !strings.Contains(resTool.Answer.Text, `"temp":22`) {
		t.Fatalf("after_tool=%+v", resTool)
	}

	// HasImages matcher.
	reqImg := &openai.Request{
		Endpoint: openai.EndpointChat,
		Model:    "human-gpt",
		Summary: openai.Summary{
			Messages: []openai.Message{{Role: "user", Text: "look", Images: []string{"https://example.com/a.png"}}},
			Images:   1,
		},
	}
	if resImg := e.Match(reqImg); resImg == nil || resImg.RuleName != "image_check" {
		t.Fatalf("image_check=%+v", resImg)
	}

	// AutoJSON matcher.
	reqJSON := &openai.Request{
		Endpoint: openai.EndpointChat,
		Model:    "human-gpt",
		Summary: openai.Summary{
			Messages: []openai.Message{{Role: "user", Text: "json please"}},
			ResponseFormat: map[string]any{
				"type": "json_schema",
				"json_schema": map[string]any{
					"name":   "weather",
					"schema": map[string]any{"type": "object", "required": []any{"city"}, "properties": map[string]any{"city": map[string]any{"type": "string"}}},
				},
			},
		},
	}
	resJSON := e.Match(reqJSON)
	if resJSON == nil || resJSON.RuleName != "auto_json_rule" || !strings.Contains(resJSON.Answer.Text, `"city"`) {
		t.Fatalf("auto_json_rule=%+v", resJSON)
	}
}

func TestMultiTurnRuleValidationErrors(t *testing.T) {
	bad := []string{
		"rules:\n  - name: bad_role\n    match:\n      last_role: boss\n    reply:\n      text: hi\n",
		"rules:\n  - name: bad_sys\n    match:\n      system_regex: '[bad'\n    reply:\n      text: hi\n",
		"rules:\n  - name: bad_tool\n    match:\n      tool_result_regex: '[bad'\n    reply:\n      text: hi\n",
		"rules:\n  - name: bad_min\n    match:\n      min_messages: -1\n    reply:\n      text: hi\n",
		"rules:\n  - name: bad_range\n    match:\n      min_messages: 5\n      max_messages: 2\n    reply:\n      text: hi\n",
		"rules:\n  - name: bad_turn\n    match:\n      turn: -2\n    reply:\n      text: hi\n",
	}
	for _, y := range bad {
		if _, err := Parse([]byte(y)); err == nil {
			t.Errorf("expected parse error for:\n%s", y)
		}
	}
}

func TestRuleReasoningTemplateRendering(t *testing.T) {
	y := `
rules:
  - name: reason_rule
    mode: suggest
    match:
      user_regex: "think"
    reply:
      reasoning: "Analyzing {{last_user}} on {{model}}"
      text: "Done"
`
	e, err := Parse([]byte(y))
	if err != nil {
		t.Fatal(err)
	}
	req := &openai.Request{
		Endpoint: openai.EndpointChat,
		Model:    "gpt-test",
		Summary:  openai.Summary{Messages: []openai.Message{{Role: "user", Text: "think deeply"}}},
	}
	res := e.MatchSuggest(req)
	if res == nil || res.Answer.Reasoning != "Analyzing think deeply on gpt-test" || res.Answer.Text != "Done" {
		t.Fatalf("unexpected reasoning rule result: %+v", res)
	}
}
