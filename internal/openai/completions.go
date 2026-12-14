package openai

import (
	"fmt"
	"strings"
)

// EndpointCompletions is the legacy completions route.
const EndpointCompletions = "/v1/completions"

var completionParams = []string{
	"max_tokens", "temperature", "top_p", "seed", "stop", "echo",
	"presence_penalty", "frequency_penalty", "best_of", "n", "user", "suffix",
}

// CompletionID is the text completion id for a request.
func CompletionID(requestID string) string { return "cmpl-" + idSuffix(requestID) }

// ParseCompletions parses and validates a POST /v1/completions request body.
func ParseCompletions(raw []byte) (*Request, *APIError) {
	body, apiErr := decodeBody(raw)
	if apiErr != nil {
		return nil, apiErr
	}
	model, apiErr := requireModel(body)
	if apiErr != nil {
		return nil, apiErr
	}
	rawPrompt, ok := body["prompt"]
	if !ok {
		return nil, InvalidRequest("prompt: field required")
	}

	var promptText string
	switch p := rawPrompt.(type) {
	case string:
		promptText = p
	case []any:
		parts := make([]string, 0, len(p))
		for i, item := range p {
			s, ok := item.(string)
			if !ok {
				return nil, InvalidRequest("prompt.%d: must be a string", i)
			}
			parts = append(parts, s)
		}
		promptText = strings.Join(parts, "\n")
	default:
		return nil, InvalidRequest("prompt: must be a string or array of strings")
	}

	req := &Request{Endpoint: EndpointCompletions, Model: model, Body: body}
	commonFields(body, req)
	if opts, ok := body["stream_options"].(map[string]any); ok {
		req.IncludeUsage, _ = opts["include_usage"].(bool)
	}

	sum := Summary{
		Messages:     []Message{{Role: "user", Text: promptText}},
		Params:       pickParams(body, completionParams),
		PromptTokens: max(1, Tokens(promptText)),
		Snippet:      snippet(promptText, 120),
	}
	if sum.Snippet == "" {
		sum.Snippet = fmt.Sprintf("[%s prompt]", model)
	}
	req.Summary = sum
	return req, nil
}

// Completion is the non-streaming legacy text completion envelope.
type Completion struct {
	ID                string             `json:"id"`
	Object            string             `json:"object"`
	Created           int64              `json:"created"`
	Model             string             `json:"model"`
	SystemFingerprint string             `json:"system_fingerprint"`
	Choices           []CompletionChoice `json:"choices"`
	Usage             ChatUsage          `json:"usage"`
}

// CompletionChoice is one choice of a legacy text completion.
type CompletionChoice struct {
	Text         string `json:"text"`
	Index        int    `json:"index"`
	Logprobs     any    `json:"logprobs"`
	FinishReason string `json:"finish_reason"`
}

// BuildCompletion wraps an answer in a text_completion envelope.
func BuildCompletion(meta Meta, a Answer) *Completion {
	reason := a.FinishReason
	if reason == "" || reason == FinishToolCalls {
		reason = FinishStop
	}
	return &Completion{
		ID:                CompletionID(meta.RequestID),
		Object:            "text_completion",
		Created:           meta.Created,
		Model:             meta.Model,
		SystemFingerprint: SystemFingerprint,
		Choices: []CompletionChoice{{
			Text:         a.Text,
			Index:        0,
			Logprobs:     nil,
			FinishReason: reason,
		}},
		Usage: chatUsage(meta, a),
	}
}

// CompletionStream encodes legacy text_completion SSE frames.
type CompletionStream struct {
	meta         Meta
	includeUsage bool
	emitted      strings.Builder
}

func (s *CompletionStream) chunk(text string, finish any) string {
	return DataFrame(map[string]any{
		"id":      CompletionID(s.meta.RequestID),
		"object":  "text_completion",
		"created": s.meta.Created,
		"model":   s.meta.Model,
		"choices": []any{map[string]any{
			"text":          text,
			"index":         0,
			"logprobs":      nil,
			"finish_reason": finish,
		}},
	})
}

// Delta sends one piece of completion text.
func (s *CompletionStream) Delta(text string) []string {
	if text == "" {
		return nil
	}
	s.emitted.WriteString(text)
	return []string{s.chunk(text, nil)}
}

// Finish sends any unemitted text, the finish reason, optional usage, and [DONE].
func (s *CompletionStream) Finish(envelope any, a Answer) []string {
	env := envelope.(*Completion)
	frames := s.Delta(MissingSuffix(s.emitted.String(), a.Text))
	reason := a.FinishReason
	if reason == "" || reason == FinishToolCalls {
		reason = FinishStop
	}
	frames = append(frames, s.chunk("", reason))
	if s.includeUsage {
		frames = append(frames, DataFrame(map[string]any{
			"id":      env.ID,
			"object":  "text_completion",
			"created": env.Created,
			"model":   env.Model,
			"choices": []any{},
			"usage":   env.Usage,
		}))
	}
	return append(frames, Done)
}

// Error sends a mid-stream error payload.
func (s *CompletionStream) Error(e *APIError) []string {
	return []string{DataFrame(e.Payload())}
}
