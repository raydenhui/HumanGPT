package openai

import (
	"encoding/json"
	"strings"
)

// Done ends a chat completions stream.
const Done = "data: [DONE]\n\n"

// DataFrame encodes one chat-style "data: {...}" frame.
func DataFrame(v any) string {
	b, _ := json.Marshal(v)
	return "data: " + string(b) + "\n\n"
}

// EventFrame encodes one Responses-style "event: X / data: {...}" frame.
func EventFrame(name string, v any) string {
	b, _ := json.Marshal(v)
	return "event: " + name + "\ndata: " + string(b) + "\n\n"
}

// Stream turns live deltas and the final answer into SSE frames for one
// endpoint. Deltas may arrive before the answer; Finish sends whatever the
// client has not seen yet, so the text it builds up equals the answer.
type Stream interface {
	Delta(text string) []string
	Finish(envelope any, a Answer) []string
	Error(e *APIError) []string
}

// NewStream returns the stream encoder for an endpoint.
func NewStream(endpoint string, meta Meta, includeUsage bool) Stream {
	switch endpoint {
	case EndpointResponses:
		return &ResponsesStream{meta: meta}
	case EndpointCompletions:
		return &CompletionStream{meta: meta, includeUsage: includeUsage}
	default:
		return &ChatStream{meta: meta, includeUsage: includeUsage}
	}
}

// ---------------------------------------------------------------- chat

// ChatStream encodes chat.completion.chunk frames.
type ChatStream struct {
	meta         Meta
	includeUsage bool
	sentRole     bool
	emitted      strings.Builder
}

func (s *ChatStream) chunk(delta map[string]any, finish any) string {
	if !s.sentRole {
		delta["role"] = "assistant"
		s.sentRole = true
	}
	return DataFrame(map[string]any{
		"id":                 ChatID(s.meta.RequestID),
		"object":             "chat.completion.chunk",
		"created":            s.meta.Created,
		"model":              s.meta.Model,
		"system_fingerprint": SystemFingerprint,
		"choices":            []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish, "logprobs": nil}},
	})
}

// Delta sends one piece of text.
func (s *ChatStream) Delta(text string) []string {
	if text == "" {
		return nil
	}
	s.emitted.WriteString(text)
	return []string{s.chunk(map[string]any{"content": text}, nil)}
}

// Finish sends reasoning (if any), the rest of the text, the tool calls, the
// finish reason, usage (when asked for), and [DONE].
func (s *ChatStream) Finish(envelope any, a Answer) []string {
	env := envelope.(*ChatCompletion)
	var frames []string
	if a.Reasoning != "" {
		frames = append(frames, s.chunk(map[string]any{"reasoning_content": a.Reasoning}, nil))
	}
	frames = append(frames, s.Delta(MissingSuffix(s.emitted.String(), a.Text))...)
	if a.Refusal != "" {
		frames = append(frames, s.chunk(map[string]any{"refusal": a.Refusal}, nil))
	}
	for i, c := range a.ToolCalls {
		frames = append(frames, s.chunk(map[string]any{"tool_calls": []any{map[string]any{
			"index": i, "id": c.ID, "type": "function",
			"function": map[string]any{"name": c.Name, "arguments": ""},
		}}}, nil))
		if c.Arguments != "" {
			frames = append(frames, s.chunk(map[string]any{"tool_calls": []any{map[string]any{
				"index": i, "function": map[string]any{"arguments": c.Arguments},
			}}}, nil))
		}
	}
	if !s.sentRole {
		frames = append(frames, s.chunk(map[string]any{"content": ""}, nil))
	}
	frames = append(frames, s.chunk(map[string]any{}, a.FinishReason))
	if s.includeUsage {
		frames = append(frames, DataFrame(map[string]any{
			"id": env.ID, "object": "chat.completion.chunk", "created": env.Created,
			"model": env.Model, "system_fingerprint": SystemFingerprint,
			"choices": []any{}, "usage": env.Usage,
		}))
	}
	return append(frames, Done)
}

// Error ends the stream the way the OpenAI API does: data: {"error": {...}}.
// The openai SDK raises APIError when it reads it.
func (s *ChatStream) Error(e *APIError) []string {
	return []string{DataFrame(e.Payload())}
}

// ---------------------------------------------------------------- responses

// ResponsesStream encodes Responses API events.
type ResponsesStream struct {
	meta     Meta
	seq      int
	started  bool
	msgOpen  bool
	msgIndex int
	emitted  strings.Builder
}

func (s *ResponsesStream) event(name string, payload map[string]any) string {
	payload["type"] = name
	payload["sequence_number"] = s.seq
	s.seq++
	return EventFrame(name, payload)
}

func (s *ResponsesStream) skeleton() *Response {
	r := BuildResponse(s.meta, Answer{FinishReason: FinishStop})
	r.Status = "in_progress"
	r.Output = []any{}
	r.Usage = nil
	return r
}

func (s *ResponsesStream) start() []string {
	if s.started {
		return nil
	}
	s.started = true
	sk := s.skeleton()
	return []string{
		s.event("response.created", map[string]any{"response": sk}),
		s.event("response.in_progress", map[string]any{"response": sk}),
	}
}

func (s *ResponsesStream) openMessageAt(index int) []string {
	if s.msgOpen {
		return nil
	}
	s.msgOpen = true
	s.msgIndex = index
	id := MessageItemID(s.meta.RequestID)
	item := newMessageItem(id, "", "in_progress")
	item.Content = []OutputText{}
	return []string{
		s.event("response.output_item.added", map[string]any{"output_index": index, "item": item}),
		s.event("response.content_part.added", map[string]any{
			"item_id": id, "output_index": index, "content_index": 0,
			"part": OutputText{Type: "output_text", Text: "", Annotations: []any{}},
		}),
	}
}

func (s *ResponsesStream) deltaAt(index int, text string) []string {
	if text == "" {
		return nil
	}
	frames := append(s.start(), s.openMessageAt(index)...)
	s.emitted.WriteString(text)
	return append(frames, s.event("response.output_text.delta", map[string]any{
		"item_id": MessageItemID(s.meta.RequestID), "output_index": s.msgIndex, "content_index": 0,
		"delta": text, "logprobs": []any{},
	}))
}

// Delta sends one piece of text, opening the response and message first.
func (s *ResponsesStream) Delta(text string) []string {
	return s.deltaAt(0, text)
}

// Finish closes output items, streams reasoning / function calls, and sends
// response.completed (or response.incomplete).
func (s *ResponsesStream) Finish(envelope any, a Answer) []string {
	env := envelope.(*Response)
	frames := s.start()

	ordered := env.Output
	if s.msgOpen {
		// Live deltas already opened the message item at output_index 0; keep indices consistent.
		var msgItems, others []any
		for _, out := range env.Output {
			if _, ok := out.(MessageItem); ok {
				msgItems = append(msgItems, out)
			} else {
				others = append(others, out)
			}
		}
		if len(msgItems) > 0 {
			ordered = append(msgItems, others...)
			env.Output = ordered
		}
	}

	for index, out := range ordered {
		switch item := out.(type) {
		case ReasoningItem:
			added := item
			added.Status = "in_progress"
			added.Summary = []ReasoningSummaryPart{}
			summaryText := ""
			if len(item.Summary) > 0 {
				summaryText = item.Summary[0].Text
			}
			frames = append(frames,
				s.event("response.output_item.added", map[string]any{"output_index": index, "item": added}),
				s.event("response.reasoning_summary_part.added", map[string]any{
					"item_id": item.ID, "output_index": index, "summary_index": 0,
					"part": ReasoningSummaryPart{Type: "summary_text", Text: ""},
				}),
				s.event("response.reasoning_summary_text.delta", map[string]any{
					"item_id": item.ID, "output_index": index, "summary_index": 0,
					"delta": summaryText,
				}),
				s.event("response.reasoning_summary_text.done", map[string]any{
					"item_id": item.ID, "output_index": index, "summary_index": 0,
					"text": summaryText,
				}),
				s.event("response.reasoning_summary_part.done", map[string]any{
					"item_id": item.ID, "output_index": index, "summary_index": 0,
					"part": ReasoningSummaryPart{Type: "summary_text", Text: summaryText},
				}),
				s.event("response.output_item.done", map[string]any{"output_index": index, "item": item}),
			)
		case MessageItem:
			if len(item.Content) > 0 && item.Content[0].Type == "refusal" {
				id := item.ID
				blank := item
				blank.Content, blank.Status = []OutputText{}, "in_progress"
				frames = append(frames,
					s.event("response.output_item.added", map[string]any{"output_index": index, "item": blank}),
					s.event("response.content_part.added", map[string]any{
						"item_id": id, "output_index": index, "content_index": 0,
						"part": OutputText{Type: "refusal"},
					}),
					s.event("response.refusal.done", map[string]any{
						"item_id": id, "output_index": index, "content_index": 0, "refusal": item.Content[0].Refusal,
					}),
					s.event("response.content_part.done", map[string]any{
						"item_id": id, "output_index": index, "content_index": 0, "part": item.Content[0],
					}),
					s.event("response.output_item.done", map[string]any{"output_index": index, "item": item}),
				)
				break
			}
			text := ""
			var part OutputText
			if len(item.Content) > 0 {
				text = item.Content[0].Text
				part = item.Content[0]
			}
			frames = append(frames, s.openMessageAt(index)...)
			frames = append(frames, s.deltaAt(index, MissingSuffix(s.emitted.String(), text))...)
			frames = append(frames,
				s.event("response.output_text.done", map[string]any{
					"item_id": item.ID, "output_index": index, "content_index": 0, "text": text, "logprobs": []any{},
				}),
				s.event("response.content_part.done", map[string]any{
					"item_id": item.ID, "output_index": index, "content_index": 0, "part": part,
				}),
				s.event("response.output_item.done", map[string]any{"output_index": index, "item": item}),
			)
		case FunctionCallItem:
			added := item
			added.Arguments, added.Status = "", "in_progress"
			frames = append(frames, s.event("response.output_item.added", map[string]any{"output_index": index, "item": added}))
			if item.Arguments != "" {
				frames = append(frames, s.event("response.function_call_arguments.delta", map[string]any{
					"item_id": item.ID, "output_index": index, "delta": item.Arguments,
				}))
			}
			frames = append(frames,
				s.event("response.function_call_arguments.done", map[string]any{
					"item_id": item.ID, "output_index": index, "name": item.Name, "arguments": item.Arguments,
				}),
				s.event("response.output_item.done", map[string]any{"output_index": index, "item": item}),
			)
		}
	}

	final := "response.completed"
	if env.Status == "incomplete" {
		final = "response.incomplete"
	}
	return append(frames, s.event(final, map[string]any{"response": env}))
}

// Error ends the stream with an "error" event, as the OpenAI API does.
func (s *ResponsesStream) Error(e *APIError) []string {
	return []string{s.event("error", map[string]any{"code": e.Code, "message": e.Message, "param": e.Param})}
}
