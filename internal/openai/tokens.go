package openai

import (
	"encoding/json"
	"strings"
)

// Usage numbers are an estimate: OpenAI's tokenizer is not public. The rule is
// UTF-8 bytes / 4, plus one, so the same text always gives the same number.
const (
	bytesPerToken   = 4
	dataImageCost   = 765
	remoteImageCost = 85
)

// Tokens estimates the token count of a piece of text. It is at least 1.
func Tokens(text string) int {
	return len(text)/bytesPerToken + 1
}

func imageCost(url string) int {
	if strings.HasPrefix(url, "data:") {
		return dataImageCost
	}
	return remoteImageCost
}

func countParts(parts []any) int {
	total := 0
	for _, p := range parts {
		part, ok := p.(map[string]any)
		if !ok {
			continue
		}
		switch part["type"] {
		case "text", "input_text", "output_text":
			if s, ok := part["text"].(string); ok {
				total += Tokens(s)
			}
		case "image_url", "input_image", "image":
			total += imageCost(imageURL(part))
		}
	}
	return total
}

// imageURL reads the URL or inline data URI of an image part across OpenAI
// chat/responses shapes ("image_url", "input_image") and Anthropic/generic
// ("image") shapes.
func imageURL(part map[string]any) string {
	switch v := part["image_url"].(type) {
	case string:
		return v
	case map[string]any:
		if s, _ := v["url"].(string); s != "" {
			return s
		}
	}
	if src, ok := part["source"].(map[string]any); ok {
		if typ, _ := src["type"].(string); typ == "base64" {
			data, _ := src["data"].(string)
			if data != "" {
				mediaType, _ := src["media_type"].(string)
				if mediaType == "" {
					mediaType = "image/png"
				}
				return "data:" + mediaType + ";base64," + data
			}
		}
		if u, _ := src["url"].(string); u != "" {
			return u
		}
	}
	if u, _ := part["url"].(string); u != "" {
		return u
	}
	if data, _ := part["data"].(string); data != "" {
		mime, _ := part["mimeType"].(string)
		if mime == "" {
			mime, _ = part["mime_type"].(string)
		}
		if mime == "" {
			mime = "image/png"
		}
		return "data:" + mime + ";base64," + data
	}
	return ""
}

func countTools(tools []any) int {
	total := 0
	for _, t := range tools {
		b, _ := json.Marshal(t)
		total += Tokens(string(b))
	}
	return total
}

func countChatMessages(messages []any) int {
	total := 0
	for _, m := range messages {
		msg, ok := m.(map[string]any)
		if !ok {
			continue
		}
		switch c := msg["content"].(type) {
		case string:
			total += Tokens(c)
		case []any:
			total += countParts(c)
		default:
			if calls, ok := msg["tool_calls"].([]any); ok {
				for _, call := range calls {
					if cm, ok := call.(map[string]any); ok {
						b, _ := json.Marshal(cm["function"])
						total += Tokens(string(b))
					}
				}
			}
		}
		if name, ok := msg["name"].(string); ok {
			total += Tokens(name)
		}
	}
	return total
}

func countInputItems(items []any) int {
	total := 0
	for _, it := range items {
		item, ok := it.(map[string]any)
		if !ok {
			continue
		}
		switch c := item["content"].(type) {
		case string:
			total += Tokens(c)
		case []any:
			total += countParts(c)
		}
		switch o := item["output"].(type) {
		case string:
			total += Tokens(o)
		case []any:
			total += countParts(o)
		}
		if args, ok := item["arguments"].(string); ok {
			total += Tokens(args)
		}
	}
	return total
}

// ReasoningTokens estimates the reasoning tokens of an answer.
func ReasoningTokens(a Answer) int {
	if a.Reasoning == "" {
		return 0
	}
	return Tokens(a.Reasoning)
}

// CompletionTokens estimates the tokens of an answer, including reasoning and tool calls.
func CompletionTokens(a Answer) int {
	total := Tokens(a.Text) + ReasoningTokens(a)
	if a.Refusal != "" {
		total += Tokens(a.Refusal)
	}
	for _, c := range a.ToolCalls {
		total += Tokens(c.Name + c.Arguments)
	}
	return total
}
