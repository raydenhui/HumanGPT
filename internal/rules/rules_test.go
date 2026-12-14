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
