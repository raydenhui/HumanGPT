package openai

import (
	"bytes"
	"encoding/json"
	"strings"
)

// Endpoints served under /v1.
const (
	EndpointChat      = "/v1/chat/completions"
	EndpointResponses = "/v1/responses"
)

// Stream modes. In word-chunk mode the operator's words reach the client as
// they are typed. In char-chunk mode typed characters stream after a grace
// delay so typos can be fixed. In once mode the whole answer is sent at the end.
const (
	ModeWordChunk = "word-chunk"
	ModeCharChunk = "char-chunk"
	ModeOnce      = "once"
)

// ValidMode reports whether m is a known stream mode.
func ValidMode(m string) bool {
	return m == ModeWordChunk || m == ModeCharChunk || m == ModeOnce
}

// Request is a parsed /v1 call.
type Request struct {
	Endpoint     string
	Model        string
	Stream       bool
	IncludeUsage bool
	// StreamMode is the per-request override from the non-OpenAI
	// "stream_mode" field, or "" when the caller did not send one.
	StreamMode string
	Body       map[string]any
	Summary    Summary
}

// Summary is what the operator sees: the conversation and options, normalized
// across chat completions and the Responses API.
type Summary struct {
	Messages       []Message      `json:"messages"`
	Tools          []Tool         `json:"tools,omitempty"`
	ToolChoice     any            `json:"tool_choice,omitempty"`
	ResponseFormat any            `json:"response_format,omitempty"`
	Params         map[string]any `json:"params,omitempty"`
	PromptTokens   int            `json:"prompt_tokens"`
	Snippet        string         `json:"snippet"`
	Images         int            `json:"images"`
}

// Message is one turn of the conversation.
type Message struct {
	Role       string     `json:"role"`
	Text       string     `json:"text,omitempty"`
	Images     []string   `json:"images,omitempty"`
	ToolCalls  []ToolCall `json:"tool_calls,omitempty"`
	ToolCallID string     `json:"tool_call_id,omitempty"`
	Name       string     `json:"name,omitempty"`
}

// Tool is a function the caller offered.
type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
	Strict      bool            `json:"strict,omitempty"`
}

// ToolCall is a function call, in a request's history or in an answer.
type ToolCall struct {
	ID        string `json:"id,omitempty"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

var chatRoles = map[string]bool{"system": true, "user": true, "assistant": true, "tool": true, "developer": true}

var chatParams = []string{
	"max_tokens", "max_completion_tokens", "temperature", "top_p", "seed", "stop",
	"presence_penalty", "frequency_penalty", "logprobs", "top_logprobs", "n", "user",
	"metadata", "parallel_tool_calls",
}

var responsesParams = []string{
	"max_output_tokens", "temperature", "top_p", "seed", "metadata", "store",
	"previous_response_id", "include", "parallel_tool_calls", "user", "truncation",
}

func decodeBody(raw []byte) (map[string]any, *APIError) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, BadJSON()
	}
	body, ok := v.(map[string]any)
	if !ok {
		return nil, InvalidRequest("body must be a JSON object")
	}
	return body, nil
}

func requireModel(body map[string]any) (string, *APIError) {
	v, ok := body["model"]
	if !ok {
		return "", InvalidRequest("model: field required")
	}
	s, ok := v.(string)
	if !ok || strings.TrimSpace(s) == "" {
		return "", InvalidRequest("model: must be a non-empty string")
	}
	return s, nil
}

func commonFields(body map[string]any, req *Request) {
	req.Stream, _ = body["stream"].(bool)
	if m, ok := body["stream_mode"].(string); ok && ValidMode(m) {
		req.StreamMode = m
	}
}

func pickParams(body map[string]any, keys []string) map[string]any {
	out := map[string]any{}
	for _, k := range keys {
		if v, ok := body[k]; ok && v != nil {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ParseChat parses and checks a POST /v1/chat/completions body. Unknown
// fields are kept, as the real API ignores them.
func ParseChat(raw []byte) (*Request, *APIError) {
	body, apiErr := decodeBody(raw)
	if apiErr != nil {
		return nil, apiErr
	}
	model, apiErr := requireModel(body)
	if apiErr != nil {
		return nil, apiErr
	}
	rawMessages, ok := body["messages"]
	if !ok {
		return nil, InvalidRequest("messages: field required")
	}
	messages, ok := rawMessages.([]any)
	if !ok {
		return nil, InvalidRequest("messages: must be an array")
	}

	req := &Request{Endpoint: EndpointChat, Model: model, Body: body}
	commonFields(body, req)
	if opts, ok := body["stream_options"].(map[string]any); ok {
		req.IncludeUsage, _ = opts["include_usage"].(bool)
	}

	sum := Summary{Params: pickParams(body, chatParams), ToolChoice: body["tool_choice"], ResponseFormat: body["response_format"]}
	for i, m := range messages {
		msg, ok := m.(map[string]any)
		if !ok {
			return nil, InvalidRequest("messages.%d: must be an object", i)
		}
		role, _ := msg["role"].(string)
		if !chatRoles[role] {
			return nil, InvalidRequest("messages.%d.role: unsupported message role %q", i, role)
		}
		if _, has := msg["content"]; role == "user" && !has {
			return nil, InvalidRequest("messages.%d.content: field required", i)
		}
		out := Message{Role: role}
		switch c := msg["content"].(type) {
		case nil:
		case string:
			out.Text = c
		case []any:
			text, images, err := readParts(c, i)
			if err != nil {
				return nil, err
			}
			out.Text, out.Images = text, images
		default:
			return nil, InvalidRequest("messages.%d.content: must be a string or an array of content parts", i)
		}
		out.Name, _ = msg["name"].(string)
		out.ToolCallID, _ = msg["tool_call_id"].(string)
		if calls, ok := msg["tool_calls"].([]any); ok {
			for _, c := range calls {
				cm, _ := c.(map[string]any)
				fn, _ := cm["function"].(map[string]any)
				call := ToolCall{}
				call.ID, _ = cm["id"].(string)
				call.Name, _ = fn["name"].(string)
				call.Arguments, _ = fn["arguments"].(string)
				out.ToolCalls = append(out.ToolCalls, call)
			}
		}
		sum.Messages = append(sum.Messages, out)
	}

	tools, apiErr := readTools(body["tools"])
	if apiErr != nil {
		return nil, apiErr
	}
	sum.Tools = tools
	sum.PromptTokens = max(1, countChatMessages(messages)+countTools(asSlice(body["tools"])))
	finishSummary(&sum)
	req.Summary = sum
	return req, nil
}

// ParseResponses parses and checks a POST /v1/responses body.
func ParseResponses(raw []byte) (*Request, *APIError) {
	body, apiErr := decodeBody(raw)
	if apiErr != nil {
		return nil, apiErr
	}
	model, apiErr := requireModel(body)
	if apiErr != nil {
		return nil, apiErr
	}
	rawInput, ok := body["input"]
	if !ok {
		return nil, InvalidRequest("input: field required")
	}

	req := &Request{Endpoint: EndpointResponses, Model: model, Body: body}
	commonFields(body, req)

	sum := Summary{Params: pickParams(body, responsesParams), ToolChoice: body["tool_choice"]}
	if text, ok := body["text"].(map[string]any); ok {
		sum.ResponseFormat = text["format"]
	}
	instructions, _ := body["instructions"].(string)
	if instructions != "" {
		sum.Messages = append(sum.Messages, Message{Role: "system", Text: instructions})
	}

	var items []any
	switch v := rawInput.(type) {
	case string:
		items = []any{map[string]any{"type": "message", "role": "user", "content": v}}
	case []any:
		for i, it := range v {
			switch item := it.(type) {
			case string:
				items = append(items, map[string]any{"type": "message", "role": "user", "content": item})
			case map[string]any:
				items = append(items, item)
			default:
				return nil, InvalidRequest("input.%d: must be a string or an object", i)
			}
		}
	default:
		return nil, InvalidRequest("input: must be a string or an array of input items")
	}

	for i, it := range items {
		item := it.(map[string]any)
		typ, _ := item["type"].(string)
		if typ == "" {
			typ = "message"
		}
		switch typ {
		case "message":
			role, _ := item["role"].(string)
			if role == "" {
				role = "user"
			}
			out := Message{Role: role}
			switch c := item["content"].(type) {
			case nil:
			case string:
				out.Text = c
			case []any:
				text, images, err := readParts(c, i)
				if err != nil {
					return nil, err
				}
				out.Text, out.Images = text, images
			default:
				return nil, InvalidRequest("input.%d.content: must be a string or an array of content parts", i)
			}
			sum.Messages = append(sum.Messages, out)
		case "function_call":
			call := ToolCall{}
			call.ID, _ = item["call_id"].(string)
			call.Name, _ = item["name"].(string)
			call.Arguments, _ = item["arguments"].(string)
			sum.Messages = append(sum.Messages, Message{Role: "assistant", ToolCalls: []ToolCall{call}})
		case "function_call_output":
			out := Message{Role: "tool"}
			out.ToolCallID, _ = item["call_id"].(string)
			switch o := item["output"].(type) {
			case string:
				out.Text = o
			case []any:
				text, images, err := readParts(o, i)
				if err != nil {
					return nil, err
				}
				out.Text, out.Images = text, images
			}
			sum.Messages = append(sum.Messages, out)
		default:
			// Unknown item types are kept in the body but not shown.
		}
	}

	tools, apiErr := readTools(body["tools"])
	if apiErr != nil {
		return nil, apiErr
	}
	sum.Tools = tools
	prompt := countInputItems(items) + countTools(asSlice(body["tools"]))
	if instructions != "" {
		prompt += Tokens(instructions)
	}
	sum.PromptTokens = max(1, prompt)
	finishSummary(&sum)
	req.Summary = sum
	return req, nil
}

func asSlice(v any) []any {
	s, _ := v.([]any)
	return s
}

func readParts(parts []any, index int) (string, []string, *APIError) {
	var texts, images []string
	for j, p := range parts {
		part, ok := p.(map[string]any)
		if !ok {
			return "", nil, InvalidRequest("messages.%d.content.%d: must be an object", index, j)
		}
		typ, ok := part["type"].(string)
		if !ok {
			return "", nil, InvalidRequest("messages.%d.content.%d.type: field required", index, j)
		}
		switch typ {
		case "text", "input_text", "output_text":
			s, ok := part["text"].(string)
			if !ok {
				return "", nil, InvalidRequest("messages.%d.content.%d.text: field required", index, j)
			}
			texts = append(texts, s)
		case "image_url", "input_image", "image":
			url := imageURL(part)
			if url == "" {
				return "", nil, InvalidRequest("messages.%d.content.%d.image_url: field required", index, j)
			}
			images = append(images, url)
		}
	}
	return strings.Join(texts, "\n"), images, nil
}

// readTools accepts both tool shapes: chat nests the schema under
// "function", the Responses API puts name and parameters at the top level.
func readTools(v any) ([]Tool, *APIError) {
	if v == nil {
		return nil, nil
	}
	list, ok := v.([]any)
	if !ok {
		return nil, InvalidRequest("tools: must be an array")
	}
	var tools []Tool
	for i, t := range list {
		tm, ok := t.(map[string]any)
		if !ok {
			return nil, InvalidRequest("tools.%d: must be an object", i)
		}
		typ, _ := tm["type"].(string)
		if typ != "function" {
			// Built-in tools (web_search, file_search, ...) are listed by type.
			if typ == "" {
				return nil, InvalidRequest("tools.%d.type: field required", i)
			}
			tools = append(tools, Tool{Name: typ})
			continue
		}
		src := tm
		if fn, ok := tm["function"].(map[string]any); ok {
			src = fn
		}
		name, _ := src["name"].(string)
		if name == "" {
			return nil, InvalidRequest("tools.%d.function.name: field required", i)
		}
		tool := Tool{Name: name}
		tool.Description, _ = src["description"].(string)
		tool.Strict, _ = src["strict"].(bool)
		if params, ok := src["parameters"]; ok && params != nil {
			tool.Parameters, _ = json.Marshal(params)
		}
		tools = append(tools, tool)
	}
	return tools, nil
}

func finishSummary(sum *Summary) {
	for _, m := range sum.Messages {
		sum.Images += len(m.Images)
	}
	for i := len(sum.Messages) - 1; i >= 0; i-- {
		m := sum.Messages[i]
		if m.Role == "user" && (m.Text != "" || len(m.Images) > 0) {
			sum.Snippet = snippet(m.Text, 120)
			if sum.Snippet == "" {
				sum.Snippet = "[image]"
			}
			return
		}
	}
	if len(sum.Messages) > 0 {
		sum.Snippet = snippet(sum.Messages[len(sum.Messages)-1].Text, 120)
	}
}

func snippet(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n-1]) + "…"
}
