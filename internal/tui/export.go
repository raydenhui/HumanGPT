package tui

import (
	"encoding/json"
	"errors"

	"github.com/raydenhui/HumanGPT/internal/client"
	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/replay"
	"github.com/raydenhui/HumanGPT/internal/rules"
)

func extractSavedAnswer(d *client.RequestDetail) (openai.Answer, error) {
	var ans openai.Answer
	if d == nil {
		return ans, errors.New("no request selected")
	}
	if len(d.Answer) == 0 || string(d.Answer) == "null" {
		return ans, errors.New("request has no saved answer to export")
	}
	if err := json.Unmarshal(d.Answer, &ans); err != nil {
		return ans, err
	}
	return ans, nil
}

// BuildYAMLRuleFromDetail creates a YAML rule entry (wrapped in a rules.File)
// from a History request detail and its saved answer.
func BuildYAMLRuleFromDetail(d *client.RequestDetail) (string, error) {
	ans, err := extractSavedAnswer(d)
	if err != nil {
		return "", err
	}
	return rules.BuildYAMLRule(d.Request.ID, d.Request.Endpoint, d.Request.Model, d.Summary, ans)
}

// AppendRuleToFile writes or appends an exported rule into path.
func AppendRuleToFile(path string, d *client.RequestDetail) error {
	ans, err := extractSavedAnswer(d)
	if err != nil {
		return err
	}
	return rules.AppendRuleToFile(path, d.Request.ID, d.Request.Endpoint, d.Request.Model, d.Summary, ans)
}

// SaveReplayFixtureFromDetail records a History request/answer pair to dir as a replay fixture.
func SaveReplayFixtureFromDetail(dir string, d *client.RequestDetail) error {
	ans, err := extractSavedAnswer(d)
	if err != nil {
		return err
	}
	rec, err := replay.NewRecorder(dir)
	if err != nil {
		return err
	}
	return rec.Record(d.Request.ID, d.Request.Endpoint, d.Request.Model, d.Summary, ans)
}
