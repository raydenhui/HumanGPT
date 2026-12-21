package rules

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/raydenhui/HumanGPT/internal/openai"
)

func shortRequestID(id string) string {
	if len(id) > 10 {
		return id[:10]
	}
	return id
}

func firstNonEmptyUserText(sum openai.Summary) string {
	for i := len(sum.Messages) - 1; i >= 0; i-- {
		if sum.Messages[i].Role == "user" && strings.TrimSpace(sum.Messages[i].Text) != "" {
			return strings.TrimSpace(sum.Messages[i].Text)
		}
	}
	return ""
}

// BuildYAMLRule creates a YAML rule document from a recorded request and answer.
func BuildYAMLRule(reqID, endpoint, model string, sum openai.Summary, ans openai.Answer) (string, error) {
	rule := Rule{
		Name: "export-" + shortRequestID(reqID),
		Mode: ModeAuto,
		Match: MatchSpec{
			Endpoint: endpoint,
			Model:    model,
		},
	}
	if u := firstNonEmptyUserText(sum); u != "" {
		firstLine, _, _ := strings.Cut(u, "\n")
		rule.Match.UserRegex = "^" + regexp.QuoteMeta(firstLine)
	}
	if len(ans.ToolCalls) > 0 {
		for _, tc := range ans.ToolCalls {
			var parsed any
			if json.Unmarshal([]byte(tc.Arguments), &parsed) != nil {
				parsed = tc.Arguments
			}
			rule.ToolCalls = append(rule.ToolCalls, ToolCallSpec{
				Name:      tc.Name,
				Arguments: parsed,
			})
		}
	} else {
		rule.Reply = &ReplySpec{
			Text:         ans.Text,
			FinishReason: ans.FinishReason,
			Refusal:      ans.Refusal,
		}
	}

	doc := File{
		Unmatched: UnmatchedWait,
		Rules:     []Rule{rule},
	}
	raw, err := yaml.Marshal(&doc)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AppendRuleToFile writes or appends an exported rule into path.
func AppendRuleToFile(path, reqID, endpoint, model string, sum openai.Summary, ans openai.Answer) error {
	if strings.TrimSpace(path) == "" {
		return errors.New("rule file path is required")
	}
	content, err := BuildYAMLRule(reqID, endpoint, model, sum, ans)
	if err != nil {
		return err
	}
	var nextDoc File
	if err := yaml.Unmarshal([]byte(content), &nextDoc); err != nil {
		return err
	}
	if raw, err := os.ReadFile(path); err == nil {
		var existing File
		if yaml.Unmarshal(raw, &existing) == nil && len(existing.Rules) > 0 {
			existing.Rules = append(existing.Rules, nextDoc.Rules...)
			if existing.Unmatched == "" {
				existing.Unmatched = UnmatchedWait
			}
			merged, err := yaml.Marshal(&existing)
			if err != nil {
				return err
			}
			return os.WriteFile(path, merged, 0o600)
		}
	}
	return os.WriteFile(path, []byte(content), 0o600)
}
