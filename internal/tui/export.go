package tui

import (
	"encoding/json"
	"errors"
	"os"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/replay"
	"github.com/raydenhui/HumanGPT/internal/rules"
)

func lastUserText(sum openai.Summary) string {
	for i := len(sum.Messages) - 1; i >= 0; i-- {
		if sum.Messages[i].Role == "user" && strings.TrimSpace(sum.Messages[i].Text) != "" {
			return strings.TrimSpace(sum.Messages[i].Text)
		}
	}
	return ""
}

// BuildYAMLRuleFromDetail creates a YAML rule entry (wrapped in a rules.File)
// from a History request detail and its saved answer.
func BuildYAMLRuleFromDetail(d *client.RequestDetail) (string, error) {
	if d == nil {
		return "", errors.New("no request selected")
	}
	var ans openai.Answer
	if len(d.Answer) == 0 || string(d.Answer) == "null" {
		return "", errors.New("request has no saved answer to export")
	}
	if err := json.Unmarshal(d.Answer, &ans); err != nil {
		return "", err
	}

	rule := rules.Rule{
		Name: "export-" + shortID(d.Request.ID),
		Mode: rules.ModeAuto,
		Match: rules.MatchSpec{
			Endpoint: d.Request.Endpoint,
			Model:    d.Request.Model,
		},
	}
	if u := lastUserText(d.Summary); u != "" {
		firstLine, _, _ := strings.Cut(u, "\n")
		rule.Match.UserRegex = "^" + regexp.QuoteMeta(firstLine)
	}
	if len(ans.ToolCalls) > 0 {
		for _, tc := range ans.ToolCalls {
			var parsed any
			if json.Unmarshal([]byte(tc.Arguments), &parsed) != nil {
				parsed = tc.Arguments
			}
			rule.ToolCalls = append(rule.ToolCalls, rules.ToolCallSpec{
				Name:      tc.Name,
				Arguments: parsed,
			})
		}
	} else {
		rule.Reply = &rules.ReplySpec{
			Text:         ans.Text,
			FinishReason: ans.FinishReason,
			Refusal:      ans.Refusal,
		}
	}

	doc := rules.File{
		Unmatched: rules.UnmatchedWait,
		Rules:     []rules.Rule{rule},
	}
	raw, err := yaml.Marshal(&doc)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// AppendRuleToFile writes or appends an exported rule into path.
func AppendRuleToFile(path string, d *client.RequestDetail) error {
	content, err := BuildYAMLRuleFromDetail(d)
	if err != nil {
		return err
	}
	var nextDoc rules.File
	if err := yaml.Unmarshal([]byte(content), &nextDoc); err != nil {
		return err
	}
	if raw, err := os.ReadFile(path); err == nil {
		var existing rules.File
		if yaml.Unmarshal(raw, &existing) == nil && len(existing.Rules) > 0 {
			existing.Rules = append(existing.Rules, nextDoc.Rules...)
			if existing.Unmatched == "" {
				existing.Unmatched = rules.UnmatchedWait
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

// SaveReplayFixtureFromDetail records a History request/answer pair to dir as a replay fixture.
func SaveReplayFixtureFromDetail(dir string, d *client.RequestDetail) error {
	if d == nil {
		return errors.New("no request selected")
	}
	var ans openai.Answer
	if len(d.Answer) == 0 || string(d.Answer) == "null" {
		return errors.New("request has no saved answer to save")
	}
	if err := json.Unmarshal(d.Answer, &ans); err != nil {
		return err
	}
	rec, err := replay.NewRecorder(dir)
	if err != nil {
		return err
	}
	return rec.Record(d.Request.ID, d.Request.Endpoint, d.Request.Model, d.Summary, ans)
}
