package openai

import "encoding/json"

// ToolChoice mode constants.
const (
	ToolChoiceAuto     = "auto"
	ToolChoiceNone     = "none"
	ToolChoiceRequired = "required"
	ToolChoiceSpecific = "specific"
)

// ToolChoiceInfo summarizes the caller's tool_choice setting.
type ToolChoiceInfo struct {
	Mode       string
	ForcedTool string
}

// ParseToolChoice normalizes Chat Completions and Responses API tool_choice
// values (strings or forced-function objects).
func ParseToolChoice(raw any) ToolChoiceInfo {
	switch v := raw.(type) {
	case string:
		switch v {
		case ToolChoiceNone:
			return ToolChoiceInfo{Mode: ToolChoiceNone}
		case ToolChoiceRequired:
			return ToolChoiceInfo{Mode: ToolChoiceRequired}
		default:
			return ToolChoiceInfo{Mode: ToolChoiceAuto}
		}
	case map[string]any:
		if fn, ok := v["function"].(map[string]any); ok {
			if name, _ := fn["name"].(string); name != "" {
				return ToolChoiceInfo{Mode: ToolChoiceSpecific, ForcedTool: name}
			}
		}
		if name, _ := v["name"].(string); name != "" {
			return ToolChoiceInfo{Mode: ToolChoiceSpecific, ForcedTool: name}
		}
	}
	return ToolChoiceInfo{Mode: ToolChoiceAuto}
}

// ResponseFormatInfo describes structured output requirements from
// response_format (Chat) or text.format (Responses).
type ResponseFormatInfo struct {
	Kind   string // "", "json_object", or "json_schema"
	Name   string
	Schema json.RawMessage
	Strict bool
}

// ParseResponseFormat normalizes Chat Completions response_format and
// Responses API text.format values.
func ParseResponseFormat(raw any) ResponseFormatInfo {
	m, ok := raw.(map[string]any)
	if !ok {
		return ResponseFormatInfo{}
	}
	typ, _ := m["type"].(string)
	switch typ {
	case "json_object":
		return ResponseFormatInfo{Kind: "json_object"}
	case "json_schema":
		src := m
		if sub, ok := m["json_schema"].(map[string]any); ok {
			src = sub
		}
		info := ResponseFormatInfo{Kind: "json_schema"}
		info.Name, _ = src["name"].(string)
		info.Strict, _ = src["strict"].(bool)
		if sc, ok := src["schema"]; ok && sc != nil {
			info.Schema, _ = json.Marshal(sc)
		}
		return info
	default:
		return ResponseFormatInfo{}
	}
}
