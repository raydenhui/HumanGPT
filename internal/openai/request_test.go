package openai

import (
	"encoding/json"
	"strings"
	"testing"
)

func mustChat(t *testing.T, body string) *Request {
	t.Helper()
	req, err := ParseChat([]byte(body))
	if err != nil {
		t.Fatalf("ParseChat: %v", err.Message)
	}
	return req
}

func TestParseChatBasics(t *testing.T) {
	req := mustChat(t, `{"model":"m","stream":true,"stream_options":{"include_usage":true},"stream_mode":"once",
		"temperature":0.2,"unknown_field":1,
		"messages":[{"role":"system","content":"be brief"},{"role":"user","content":"hello   there\nfriend"}]}`)
	if req.Endpoint != EndpointChat || req.Model != "m" || !req.Stream || !req.IncludeUsage || req.StreamMode != ModeOnce {
		t.Fatalf("unexpected request: %+v", req)
	}
	s := req.Summary
	if len(s.Messages) != 2 || s.Messages[1].Text != "hello   there\nfriend" {
		t.Fatalf("messages: %+v", s.Messages)
	}
	if s.Snippet != "hello there friend" {
		t.Fatalf("snippet %q", s.Snippet)
	}
	if s.Params["temperature"] == nil {
		t.Fatal("temperature param missing")
	}
	if s.PromptTokens != Tokens("be brief")+Tokens("hello   there\nfriend") {
		t.Fatalf("prompt tokens %d", s.PromptTokens)
	}
}

func TestParseChatIgnoresUnknownStreamMode(t *testing.T) {
	req := mustChat(t, `{"model":"m","stream_mode":"fast","messages":[]}`)
	if req.StreamMode != "" {
		t.Fatalf("stream mode %q", req.StreamMode)
	}
}

func TestParseChatErrors(t *testing.T) {
	cases := map[string]struct {
		body, want string
		status     int
	}{
		"not json":        {`{"model":`, "not valid JSON", 400},
		"not object":      {`[1,2]`, "JSON object", 400},
		"missing model":   {`{"messages":[]}`, "model: field required", 400},
		"empty model":     {`{"model":" ","messages":[]}`, "model: must be a non-empty string", 400},
		"no messages":     {`{"model":"m"}`, "messages: field required", 400},
		"messages type":   {`{"model":"m","messages":"hi"}`, "messages: must be an array", 400},
		"bad role":        {`{"model":"m","messages":[{"role":"robot","content":"x"}]}`, "unsupported message role", 400},
		"user no content": {`{"model":"m","messages":[{"role":"user"}]}`, "messages.0.content: field required", 400},
		"content type":    {`{"model":"m","messages":[{"role":"user","content":5}]}`, "must be a string or an array", 400},
		"part no text":    {`{"model":"m","messages":[{"role":"user","content":[{"type":"text"}]}]}`, "text: field required", 400},
		"tools type":      {`{"model":"m","messages":[],"tools":{}}`, "tools: must be an array", 400},
		"tool no name":    {`{"model":"m","messages":[],"tools":[{"type":"function","function":{}}]}`, "name: field required", 400},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := ParseChat([]byte(tc.body))
			if err == nil {
				t.Fatal("expected an error")
			}
			if err.Status != tc.status || !strings.Contains(err.Message, tc.want) {
				t.Fatalf("got %d %q, want %d containing %q", err.Status, err.Message, tc.status, tc.want)
			}
		})
	}
}

func TestParseChatVisionAndToolHistory(t *testing.T) {
	req := mustChat(t, `{"model":"m","messages":[
		{"role":"user","content":[{"type":"text","text":"what is this"},
			{"type":"image_url","image_url":{"url":"data:image/png;base64,AAAA"}},
			{"type":"image_url","image_url":"https://example.com/a.png"}]},
		{"role":"assistant","content":null,"tool_calls":[{"id":"call_1","type":"function","function":{"name":"look","arguments":"{\"x\":1}"}}]},
		{"role":"tool","tool_call_id":"call_1","content":"a cat"}],
		"tools":[{"type":"function","function":{"name":"look","description":"Look","parameters":{"type":"object"}}}]}`)
	s := req.Summary
	if s.Images != 2 || len(s.Messages[0].Images) != 2 {
		t.Fatalf("images: %+v", s.Messages[0])
	}
	if s.Messages[1].ToolCalls[0] != (ToolCall{ID: "call_1", Name: "look", Arguments: `{"x":1}`}) {
		t.Fatalf("tool call: %+v", s.Messages[1].ToolCalls)
	}
	if s.Messages[2].ToolCallID != "call_1" || s.Messages[2].Text != "a cat" {
		t.Fatalf("tool result: %+v", s.Messages[2])
	}
	if len(s.Tools) != 1 || s.Tools[0].Name != "look" || s.Tools[0].Description != "Look" || string(s.Tools[0].Parameters) != `{"type":"object"}` {
		t.Fatalf("tools: %+v", s.Tools)
	}
	if s.Snippet != "what is this" {
		t.Fatalf("snippet %q", s.Snippet)
	}
	wantMin := dataImageCost + remoteImageCost
	if s.PromptTokens < wantMin {
		t.Fatalf("prompt tokens %d should count images (%d)", s.PromptTokens, wantMin)
	}
}

func TestParseResponsesStringInput(t *testing.T) {
	req, err := ParseResponses([]byte(`{"model":"m","input":"hi","instructions":"be kind","stream":true}`))
	if err != nil {
		t.Fatal(err.Message)
	}
	s := req.Summary
	if req.Endpoint != EndpointResponses || !req.Stream {
		t.Fatalf("%+v", req)
	}
	if len(s.Messages) != 2 || s.Messages[0].Role != "system" || s.Messages[1].Text != "hi" {
		t.Fatalf("messages %+v", s.Messages)
	}
	if s.PromptTokens != Tokens("hi")+Tokens("be kind") {
		t.Fatalf("prompt tokens %d", s.PromptTokens)
	}
}

func TestParseResponsesItems(t *testing.T) {
	req, err := ParseResponses([]byte(`{"model":"m","input":[
		"plain string",
		{"role":"user","content":[{"type":"input_text","text":"look"},{"type":"input_image","image_url":"https://x/y.png"}]},
		{"type":"function_call","call_id":"call_9","name":"f","arguments":"{}"},
		{"type":"function_call_output","call_id":"call_9","output":"done"},
		{"type":"reasoning","summary":[]}],
		"tools":[{"type":"function","name":"f","parameters":{"type":"object"}},{"type":"web_search"}],
		"text":{"format":{"type":"json_schema","name":"x"}},
		"tool_choice":"required"}`))
	if err != nil {
		t.Fatal(err.Message)
	}
	s := req.Summary
	if len(s.Messages) != 4 {
		t.Fatalf("messages %+v", s.Messages)
	}
	if s.Messages[1].Images[0] != "https://x/y.png" || s.Messages[2].ToolCalls[0].ID != "call_9" || s.Messages[3].ToolCallID != "call_9" {
		t.Fatalf("items %+v", s.Messages)
	}
	if len(s.Tools) != 2 || s.Tools[0].Name != "f" || s.Tools[1].Name != "web_search" {
		t.Fatalf("tools %+v", s.Tools)
	}
	if s.ToolChoice != "required" || s.ResponseFormat == nil {
		t.Fatalf("tool choice %v format %v", s.ToolChoice, s.ResponseFormat)
	}
	if s.Snippet != "look" {
		t.Fatalf("snippet %q", s.Snippet)
	}
}

func TestParseResponsesErrors(t *testing.T) {
	for body, want := range map[string]string{
		`{"model":"m"}`:                          "input: field required",
		`{"model":"m","input":5}`:                "input: must be a string or an array",
		`{"model":"m","input":[5]}`:              "input.0: must be a string or an object",
		`{"input":"x"}`:                          "model: field required",
		`{"model":"m","input":"x","tools":[{}]}`: "tools.0.type: field required",
	} {
		_, err := ParseResponses([]byte(body))
		if err == nil || !strings.Contains(err.Message, want) {
			t.Errorf("%s: got %v, want %q", body, err, want)
		}
	}
}

func TestSnippetTruncates(t *testing.T) {
	long := strings.Repeat("ab ", 100)
	got := snippet(long, 10)
	if len([]rune(got)) != 10 || !strings.HasSuffix(got, "…") {
		t.Fatalf("snippet %q", got)
	}
}

func TestTokens(t *testing.T) {
	if Tokens("") != 1 || Tokens("abcd") != 2 || Tokens("abc") != 1 {
		t.Fatal("token rule changed")
	}
	if Tokens("日本") != 2 { // 6 UTF-8 bytes
		t.Fatalf("utf-8 bytes: %d", Tokens("日本"))
	}
}

func TestErrorPayload(t *testing.T) {
	var got map[string]map[string]any
	if err := json.Unmarshal(Timeout(30).JSON(), &got); err != nil {
		t.Fatal(err)
	}
	e := got["error"]
	if e["code"] != "request_timeout" || e["type"] != "server_error" || e["param"] != nil {
		t.Fatalf("payload %v", e)
	}
	if BadJSON().Code != nil {
		t.Fatal("bad JSON has no code")
	}
	if ModelNotFound("x").Status != 404 || Discarded().Status != 503 || Interrupted().CodeString() != "server_interrupted" {
		t.Fatal("constructor fields")
	}
}

func TestValidModeAcceptsCharChunk(t *testing.T) {
	for _, mode := range []string{ModeWordChunk, ModeCharChunk, ModeOnce} {
		if !ValidMode(mode) {
			t.Fatalf("ValidMode(%q) = false, want true", mode)
		}
	}
	req := mustChat(t, `{"model":"m","stream_mode":"char-chunk","messages":[]}`)
	if req.StreamMode != ModeCharChunk {
		t.Fatalf("StreamMode=%q, want char-chunk", req.StreamMode)
	}
}

func TestParseVisionImageVariantsAndResponsesToolOutputImage(t *testing.T) {
	chatReq := mustChat(t, `{
		"model":"human-gpt",
		"messages":[{
			"role":"user",
			"content":[
				{"type":"text","text":"Check images"},
				{"type":"image","source":{"type":"base64","media_type":"image/webp","data":"AAAA"}},
				{"type":"image","url":"https://example.com/pic.jpg"}
			]
		}]
	}`)
	if chatReq.Summary.Images != 2 {
		t.Fatalf("chat images=%d, want 2", chatReq.Summary.Images)
	}
	gotImgs := chatReq.Summary.Messages[0].Images
	if len(gotImgs) != 2 || gotImgs[0] != "data:image/webp;base64,AAAA" || gotImgs[1] != "https://example.com/pic.jpg" {
		t.Fatalf("unexpected chat images: %+v", gotImgs)
	}

	respBody := `{
		"model":"human-gpt",
		"input":[
			{"type":"function_call_output","call_id":"call_1","output":[
				{"type":"input_text","text":"Screenshot attached"},
				{"type":"input_image","image_url":"data:image/png;base64,BBBB"}
			]}
		]
	}`
	respReq, err := ParseResponses([]byte(respBody))
	if err != nil {
		t.Fatal(err)
	}
	if respReq.Summary.Images != 1 || len(respReq.Summary.Messages) != 1 {
		t.Fatalf("unexpected responses summary: %+v", respReq.Summary)
	}
	msg := respReq.Summary.Messages[0]
	if msg.Role != "tool" || msg.Text != "Screenshot attached" || len(msg.Images) != 1 || msg.Images[0] != "data:image/png;base64,BBBB" {
		t.Fatalf("unexpected tool output message: %+v", msg)
	}
}
