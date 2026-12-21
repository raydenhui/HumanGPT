package openai

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// Finish reasons an operator may choose. An empty reason means "stop", or
// "tool_calls" when the answer has tool calls.
const (
	FinishStop          = "stop"
	FinishLength        = "length"
	FinishToolCalls     = "tool_calls"
	FinishContentFilter = "content_filter"
)

// Answer is what the operator sends back.
type Answer struct {
	Text         string     `json:"text"`
	Reasoning    string     `json:"reasoning,omitempty"`
	Refusal      string     `json:"refusal,omitempty"`
	ToolCalls    []ToolCall `json:"tool_calls,omitempty"`
	FinishReason string     `json:"finish_reason,omitempty"`
}

// Meta is the request data an envelope needs.
type Meta struct {
	RequestID          string
	Model              string
	PromptTokens       int
	Created            int64
	ToolChoice         any
	PreviousResponseID string
	ParallelToolCalls  *bool
}

// RandomHex returns n random bytes as hex.
func RandomHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// NewRequestID returns a fresh request id.
func NewRequestID() string { return "req_" + RandomHex(12) }

// idSuffix is the random part of a request id. The ids of everything built
// for that request share it, so a stream and its stored envelope agree.
func idSuffix(requestID string) string {
	if i := strings.IndexByte(requestID, '_'); i >= 0 {
		return requestID[i+1:]
	}
	return requestID
}

// ChatID is the chat completion id for a request.
func ChatID(requestID string) string { return "chatcmpl-" + idSuffix(requestID) }

// ResponseID is the Responses API id for a request.
func ResponseID(requestID string) string { return "resp_" + idSuffix(requestID) }

// RequestIDFromResponseID maps a Responses API id (resp_...) back to its request id (req_...).
func RequestIDFromResponseID(respID string) (string, bool) {
	suffix, ok := strings.CutPrefix(respID, "resp_")
	if !ok || suffix == "" {
		return "", false
	}
	return "req_" + suffix, true
}

// MessageItemID is the id of the Responses message item for a request.
func MessageItemID(requestID string) string { return "msg_" + idSuffix(requestID) }

// ReasoningItemID is the id of the Responses reasoning item for a request.
func ReasoningItemID(requestID string) string { return "rs_" + idSuffix(requestID) }

// Normalize checks the answer and fills in defaults: tool call ids, "{}" for
// empty arguments, and the finish reason.
func (a *Answer) Normalize() error {
	switch a.FinishReason {
	case "", FinishStop, FinishLength, FinishContentFilter, FinishToolCalls:
	default:
		return fmt.Errorf("finish_reason must be stop, length, content_filter, or tool_calls")
	}
	for i := range a.ToolCalls {
		c := &a.ToolCalls[i]
		c.Name = strings.TrimSpace(c.Name)
		if c.Name == "" {
			return fmt.Errorf("tool_calls.%d.name is required", i)
		}
		if strings.TrimSpace(c.Arguments) == "" {
			c.Arguments = "{}"
		}
		if !json.Valid([]byte(c.Arguments)) {
			return fmt.Errorf("tool_calls.%d.arguments must be valid JSON", i)
		}
		if c.ID == "" {
			c.ID = "call_" + RandomHex(12)
		}
	}
	if a.FinishReason == "" || a.FinishReason == FinishStop {
		if len(a.ToolCalls) > 0 {
			a.FinishReason = FinishToolCalls
		} else {
			a.FinishReason = FinishStop
		}
	}
	if a.FinishReason == FinishToolCalls && len(a.ToolCalls) == 0 {
		return fmt.Errorf("finish_reason tool_calls needs at least one tool call")
	}
	return nil
}

// ---------------------------------------------------------------- chat

// ChatCompletion is the non-streaming chat envelope.
type ChatCompletion struct {
	ID                string       `json:"id"`
	Object            string       `json:"object"`
	Created           int64        `json:"created"`
	Model             string       `json:"model"`
	SystemFingerprint string       `json:"system_fingerprint"`
	Choices           []ChatChoice `json:"choices"`
	Usage             ChatUsage    `json:"usage"`
}

// ChatChoice is one choice of a chat completion.
type ChatChoice struct {
	Index        int         `json:"index"`
	Message      ChatMessage `json:"message"`
	FinishReason string      `json:"finish_reason"`
	Logprobs     any         `json:"logprobs"`
}

// ChatMessage is the assistant message of a choice.
type ChatMessage struct {
	Role             string         `json:"role"`
	Content          *string        `json:"content"`
	Refusal          *string        `json:"refusal"`
	ReasoningContent string         `json:"reasoning_content,omitempty"`
	ToolCalls        []ChatToolCall `json:"tool_calls,omitempty"`
}

// ChatToolCall is a tool call in chat shape.
type ChatToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function ChatFunction `json:"function"`
}

// ChatFunction is the function part of a chat tool call.
type ChatFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// ChatUsage is the chat usage block.
type ChatUsage struct {
	PromptTokens            int            `json:"prompt_tokens"`
	CompletionTokens        int            `json:"completion_tokens"`
	TotalTokens             int            `json:"total_tokens"`
	PromptTokensDetails     map[string]int `json:"prompt_tokens_details"`
	CompletionTokensDetails map[string]int `json:"completion_tokens_details"`
}

// SystemFingerprint is sent on every chat completion.
const SystemFingerprint = "fp_humangpt"

func chatUsage(meta Meta, a Answer) ChatUsage {
	prompt := max(1, meta.PromptTokens)
	completion := CompletionTokens(a)
	return ChatUsage{
		PromptTokens:            prompt,
		CompletionTokens:        completion,
		TotalTokens:             prompt + completion,
		PromptTokensDetails:     map[string]int{"cached_tokens": 0},
		CompletionTokensDetails: map[string]int{"reasoning_tokens": ReasoningTokens(a)},
	}
}

// BuildChat wraps a normalized answer in a chat completion envelope.
func BuildChat(meta Meta, a Answer) *ChatCompletion {
	msg := ChatMessage{Role: "assistant", ReasoningContent: a.Reasoning}
	if a.Refusal != "" {
		ref := a.Refusal
		msg.Refusal = &ref
	}
	if a.Text != "" || (len(a.ToolCalls) == 0 && a.Refusal == "") {
		text := a.Text
		msg.Content = &text
	}
	for _, c := range a.ToolCalls {
		msg.ToolCalls = append(msg.ToolCalls, ChatToolCall{
			ID: c.ID, Type: "function", Function: ChatFunction{Name: c.Name, Arguments: c.Arguments},
		})
	}
	return &ChatCompletion{
		ID:                ChatID(meta.RequestID),
		Object:            "chat.completion",
		Created:           meta.Created,
		Model:             meta.Model,
		SystemFingerprint: SystemFingerprint,
		Choices:           []ChatChoice{{Index: 0, Message: msg, FinishReason: a.FinishReason}},
		Usage:             chatUsage(meta, a),
	}
}

// ---------------------------------------------------------------- responses

// Response is the non-streaming Responses API envelope.
type Response struct {
	ID                 string         `json:"id"`
	Object             string         `json:"object"`
	CreatedAt          int64          `json:"created_at"`
	Status             string         `json:"status"`
	Model              string         `json:"model"`
	Output             []any          `json:"output"`
	ParallelToolCalls  bool           `json:"parallel_tool_calls"`
	ToolChoice         any            `json:"tool_choice"`
	Tools              []any          `json:"tools"`
	Usage              *ResponseUsage `json:"usage"`
	Error              any            `json:"error"`
	IncompleteDetails  any            `json:"incomplete_details"`
	Instructions       any            `json:"instructions"`
	Metadata           map[string]any `json:"metadata"`
	PreviousResponseID *string        `json:"previous_response_id,omitempty"`
}

// ResponseUsage is the Responses usage block.
type ResponseUsage struct {
	InputTokens         int            `json:"input_tokens"`
	InputTokensDetails  map[string]int `json:"input_tokens_details"`
	OutputTokens        int            `json:"output_tokens"`
	OutputTokensDetails map[string]int `json:"output_tokens_details"`
	TotalTokens         int            `json:"total_tokens"`
}

// ReasoningSummaryPart is a summary text block inside a Responses reasoning item.
type ReasoningSummaryPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// ReasoningItem is a Responses "reasoning" output item.
type ReasoningItem struct {
	Type    string                 `json:"type"`
	ID      string                 `json:"id"`
	Status  string                 `json:"status"`
	Summary []ReasoningSummaryPart `json:"summary"`
}

// MessageItem is a Responses "message" output item.
type MessageItem struct {
	Type    string       `json:"type"`
	ID      string       `json:"id"`
	Status  string       `json:"status"`
	Role    string       `json:"role"`
	Content []OutputText `json:"content"`
}

// OutputText is the text (or refusal) content part of a message item.
type OutputText struct {
	Type        string `json:"type"`
	Text        string `json:"text"`
	Refusal     string `json:"refusal,omitempty"`
	Annotations []any  `json:"annotations"`
}

// FunctionCallItem is a Responses "function_call" output item.
type FunctionCallItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Status    string `json:"status"`
}

func newMessageItem(id, text, status string) MessageItem {
	return MessageItem{
		Type: "message", ID: id, Status: status, Role: "assistant",
		Content: []OutputText{{Type: "output_text", Text: text, Annotations: []any{}}},
	}
}

// BuildResponse wraps a normalized answer in a Responses envelope. A reasoning
// item (if present) comes first, then the message item, then function_call items.
func BuildResponse(meta Meta, a Answer) *Response {
	var output []any
	if a.Reasoning != "" {
		output = append(output, ReasoningItem{
			Type:    "reasoning",
			ID:      ReasoningItemID(meta.RequestID),
			Status:  "completed",
			Summary: []ReasoningSummaryPart{{Type: "summary_text", Text: a.Reasoning}},
		})
	}
	if a.Refusal != "" {
		output = append(output, MessageItem{
			Type: "message", ID: MessageItemID(meta.RequestID), Status: "completed", Role: "assistant",
			Content: []OutputText{{Type: "refusal", Refusal: a.Refusal}},
		})
	} else if a.Text != "" || len(a.ToolCalls) == 0 {
		output = append(output, newMessageItem(MessageItemID(meta.RequestID), a.Text, "completed"))
	}
	for i, c := range a.ToolCalls {
		output = append(output, FunctionCallItem{
			Type: "function_call", ID: fmt.Sprintf("fc_%s_%d", idSuffix(meta.RequestID), i),
			CallID: c.ID, Name: c.Name, Arguments: c.Arguments, Status: "completed",
		})
	}
	prompt := max(1, meta.PromptTokens)
	completion := CompletionTokens(a)
	toolChoice := meta.ToolChoice
	if toolChoice == nil {
		toolChoice = "auto"
	}
	parallel := true
	if meta.ParallelToolCalls != nil {
		parallel = *meta.ParallelToolCalls
	}
	r := &Response{
		ID: ResponseID(meta.RequestID), Object: "response", CreatedAt: meta.Created,
		Status: "completed", Model: meta.Model, Output: output, ParallelToolCalls: parallel,
		ToolChoice: toolChoice, Tools: []any{}, Metadata: map[string]any{},
		Usage: &ResponseUsage{
			InputTokens: prompt, InputTokensDetails: map[string]int{"cached_tokens": 0},
			OutputTokens: completion, OutputTokensDetails: map[string]int{"reasoning_tokens": ReasoningTokens(a)},
			TotalTokens: prompt + completion,
		},
	}
	if meta.PreviousResponseID != "" {
		prev := meta.PreviousResponseID
		r.PreviousResponseID = &prev
	}
	switch a.FinishReason {
	case FinishLength:
		r.Status = "incomplete"
		r.IncompleteDetails = map[string]any{"reason": "max_output_tokens"}
	case FinishContentFilter:
		r.Status = "incomplete"
		r.IncompleteDetails = map[string]any{"reason": "content_filter"}
	}
	return r
}

// MissingSuffix is the part of full not yet streamed, when emitted is a
// prefix of it. It returns "" when the texts differ, so nothing is sent twice.
func MissingSuffix(emitted, full string) string {
	if strings.HasPrefix(full, emitted) {
		return full[len(emitted):]
	}
	return ""
}
