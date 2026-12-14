package openai

import (
	"encoding/json"
	"strings"
	"testing"
)

var meta = Meta{RequestID: "req_abc123", Model: "human-gpt", PromptTokens: 10, Created: 1700000000}

func TestNormalize(t *testing.T) {
	a := Answer{Text: "hi"}
	if err := a.Normalize(); err != nil || a.FinishReason != FinishStop {
		t.Fatalf("%v %+v", err, a)
	}
	b := Answer{ToolCalls: []ToolCall{{Name: " f ", Arguments: ""}}}
	if err := b.Normalize(); err != nil {
		t.Fatal(err)
	}
	if b.FinishReason != FinishToolCalls || b.ToolCalls[0].Name != "f" || b.ToolCalls[0].Arguments != "{}" ||
		!strings.HasPrefix(b.ToolCalls[0].ID, "call_") {
		t.Fatalf("%+v", b)
	}
	for _, bad := range []Answer{
		{FinishReason: "weird"},
		{ToolCalls: []ToolCall{{Name: ""}}},
		{ToolCalls: []ToolCall{{Name: "f", Arguments: "{nope"}}},
		{FinishReason: FinishToolCalls},
	} {
		if err := bad.Normalize(); err == nil {
			t.Errorf("expected error for %+v", bad)
		}
	}
	c := Answer{Text: "cut", FinishReason: FinishLength}
	if err := c.Normalize(); err != nil || c.FinishReason != FinishLength {
		t.Fatal("length kept")
	}
}

func TestIDsShareTheRequestSuffix(t *testing.T) {
	if ChatID("req_abc") != "chatcmpl-abc" || ResponseID("req_abc") != "resp_abc" || MessageItemID("req_abc") != "msg_abc" {
		t.Fatal("ids")
	}
	if id := NewRequestID(); !strings.HasPrefix(id, "req_") || len(id) != 28 {
		t.Fatalf("request id %q", id)
	}
}

func TestBuildChatText(t *testing.T) {
	a := Answer{Text: "Hello there"}
	_ = a.Normalize()
	env := BuildChat(meta, a)
	if env.ID != "chatcmpl-abc123" || env.Object != "chat.completion" || env.Created != meta.Created {
		t.Fatalf("%+v", env)
	}
	msg := env.Choices[0].Message
	if *msg.Content != "Hello there" || msg.ToolCalls != nil || env.Choices[0].FinishReason != "stop" {
		t.Fatalf("%+v", msg)
	}
	if env.Usage.PromptTokens != 10 || env.Usage.CompletionTokens != Tokens("Hello there") ||
		env.Usage.TotalTokens != 10+Tokens("Hello there") {
		t.Fatalf("usage %+v", env.Usage)
	}
}

func TestBuildChatToolCallsHaveNullContent(t *testing.T) {
	a := Answer{ToolCalls: []ToolCall{{Name: "a", Arguments: `{"x":1}`}, {Name: "b"}}}
	_ = a.Normalize()
	env := BuildChat(meta, a)
	raw, _ := json.Marshal(env)
	var doc map[string]any
	_ = json.Unmarshal(raw, &doc)
	msg := doc["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if msg["content"] != nil {
		t.Fatalf("content should be null: %v", msg["content"])
	}
	calls := msg["tool_calls"].([]any)
	if len(calls) != 2 || calls[1].(map[string]any)["function"].(map[string]any)["arguments"] != "{}" {
		t.Fatalf("calls %v", calls)
	}
}

func TestBuildResponse(t *testing.T) {
	a := Answer{Text: "Sure.", ToolCalls: []ToolCall{{ID: "call_1", Name: "f", Arguments: `{}`}}}
	_ = a.Normalize()
	r := BuildResponse(meta, a)
	if r.ID != "resp_abc123" || r.Status != "completed" || len(r.Output) != 2 || r.ToolChoice != "auto" {
		t.Fatalf("%+v", r)
	}
	msg := r.Output[0].(MessageItem)
	fc := r.Output[1].(FunctionCallItem)
	if msg.ID != "msg_abc123" || msg.Content[0].Text != "Sure." || fc.CallID != "call_1" || fc.ID != "fc_abc123_0" {
		t.Fatalf("output %+v %+v", msg, fc)
	}
	if r.Usage.InputTokens != 10 || r.Usage.TotalTokens != r.Usage.InputTokens+r.Usage.OutputTokens {
		t.Fatalf("usage %+v", r.Usage)
	}
}

func TestBuildResponseIncomplete(t *testing.T) {
	for reason, detail := range map[string]string{FinishLength: "max_output_tokens", FinishContentFilter: "content_filter"} {
		r := BuildResponse(meta, Answer{Text: "x", FinishReason: reason})
		if r.Status != "incomplete" || r.IncompleteDetails.(map[string]any)["reason"] != detail {
			t.Errorf("%s: %+v", reason, r)
		}
	}
}

func TestBuildResponseEmptyAnswerHasMessage(t *testing.T) {
	r := BuildResponse(meta, Answer{FinishReason: FinishStop})
	if len(r.Output) != 1 || r.Output[0].(MessageItem).Content[0].Text != "" {
		t.Fatalf("%+v", r.Output)
	}
}

func TestMissingSuffix(t *testing.T) {
	cases := [][3]string{
		{"", "abc", "abc"}, {"ab", "abc", "c"}, {"abc", "abc", ""}, {"xy", "abc", ""}, {"Hello", "Hello world", " world"},
	}
	for _, c := range cases {
		if got := MissingSuffix(c[0], c[1]); got != c[2] {
			t.Errorf("MissingSuffix(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
}
