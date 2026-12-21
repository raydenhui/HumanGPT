// Package client talks to a HumanGPT server's /api/* operator API over HTTP
// and SSE. Both the embedded TUI and `humangpt attach` use it.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/user"
	"strconv"
	"strings"
	"time"

	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/rules"
)

// Error is an error returned by the operator API.
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("HTTP %d", e.Status)
}

// Meta is the server summary returned by GET /api/meta.
type Meta struct {
	Version         string       `json:"version"`
	APIBaseURL      string       `json:"api_base_url"`
	Pending         int          `json:"pending"`
	Models          []ModelEntry `json:"models"`
	Settings        Settings     `json:"settings"`
	APIKeyMode      string       `json:"api_key_mode"`
	RequestTimeoutS int          `json:"request_timeout_s"`
	OperatorCount   int          `json:"operators"`
	AutoRules       int          `json:"auto_rules"`
	RulesFile       string       `json:"rules_file,omitempty"`
	RecordDir       string       `json:"record_dir,omitempty"`
	RulesPaused     bool         `json:"rules_paused"`
}

// Settings are the operator-editable defaults.
type Settings struct {
	StreamMode      string `json:"stream_mode"`
	ChunkDelayMS    int    `json:"stream_chunk_delay_ms"`
	CharGraceMS     int    `json:"char_grace_ms"`
	APIKey          string `json:"api_key"`
	RequestTimeoutS int    `json:"request_timeout_s"`
	Theme           string `json:"theme"`
	Bell            bool   `json:"bell"`
	RulesPaused     bool   `json:"rules_paused"`
}

// ModelCapabilities advertises optional model capabilities.
type ModelCapabilities struct {
	Vision    bool `json:"vision"`
	ToolUse   bool `json:"tool_use"`
	Streaming bool `json:"streaming"`
}

// ModelEntry is one entry from the model catalog.
type ModelEntry struct {
	ID             string             `json:"id"`
	Object         string             `json:"object"`
	Created        int64              `json:"created"`
	OwnedBy        string             `json:"owned_by"`
	Description    string             `json:"description,omitempty"`
	Pricing        json.RawMessage    `json:"pricing,omitempty"`
	MaxModelLen    int                `json:"max_model_len,omitempty"`
	ContextLength  int                `json:"context_length,omitempty"`
	Capabilities   *ModelCapabilities `json:"capabilities,omitempty"`
	SupportsVision bool               `json:"supports_vision"`
}

// RequestItem is one entry in GET /api/requests.
type RequestItem struct {
	ID           string   `json:"id"`
	Endpoint     string   `json:"endpoint"`
	Model        string   `json:"model"`
	State        string   `json:"state"`
	Stream       bool     `json:"stream"`
	StreamMode   string   `json:"stream_mode"`
	CreatedAt    float64  `json:"created_at"`
	UpdatedAt    float64  `json:"updated_at"`
	AnsweredAt   *float64 `json:"answered_at"`
	AnsweredBy   *string  `json:"answered_by"`
	ClaimedBy    *string  `json:"claimed_by"`
	ClaimedAt    *float64 `json:"claimed_at"`
	Snippet      string   `json:"snippet"`
	Tools        []string `json:"tools"`
	Images       int      `json:"images"`
	PromptTokens int      `json:"prompt_tokens"`
	LiveClient   bool     `json:"live_client"`
}

// RequestDetail is returned by GET /api/requests/{id}.
type RequestDetail struct {
	Request    RequestItem       `json:"request"`
	Summary    openai.Summary    `json:"summary"`
	Body       json.RawMessage   `json:"body"`
	Response   json.RawMessage   `json:"response"`
	Answer     json.RawMessage   `json:"answer"`
	Emitted    string            `json:"emitted"`
	Suggestion *rules.Suggestion `json:"suggestion,omitempty"`
}

// Template is a saved canned reply.
type Template struct {
	Name      string  `json:"name"`
	Body      string  `json:"body"`
	CreatedAt float64 `json:"created_at"`
	UpdatedAt float64 `json:"updated_at"`
}

// AnswerInput is the body of POST /api/requests/{id}/answer.
type AnswerInput struct {
	Operator     string          `json:"operator,omitempty"`
	Text         string          `json:"text"`
	Reasoning    string          `json:"reasoning,omitempty"`
	Refusal      string          `json:"refusal,omitempty"`
	ToolCalls    []ToolCallInput `json:"tool_calls,omitempty"`
	FinishReason string          `json:"finish_reason,omitempty"`
	ChunkDelayMS int             `json:"chunk_delay_ms,omitempty"`
	StreamMode   string          `json:"stream_mode,omitempty"`
}

// ErrorInput is the body of POST /api/requests/{id}/error.
type ErrorInput = openai.InjectError

// ToolCallInput is one tool call in an AnswerInput.
type ToolCallInput struct {
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// Event is one server-sent event from GET /api/events.
type Event struct {
	Type  string `json:"type"`
	ID    string `json:"id"`
	State string `json:"state"`
}

// Client is an HTTP + SSE client for the HumanGPT operator API.
type Client struct {
	baseURL  string
	token    string
	operator string
	http     *http.Client
	stream   *http.Client
}

func normalizeOSUsername(raw string) string {
	s := strings.TrimSpace(raw)
	if i := strings.LastIndexAny(s, `\/`); i >= 0 {
		s = strings.TrimSpace(s[i+1:])
	}
	return s
}

// New builds a Client targeting baseURL (for example "http://127.0.0.1:8000").
// When operator is empty, it falls back to HUMANGPT_OPERATOR, the OS username,
// or "operator".
func New(baseURL, token, operator string) *Client {
	baseURL = strings.TrimRight(baseURL, "/")
	operator = strings.TrimSpace(operator)
	if operator == "" {
		operator = strings.TrimSpace(os.Getenv("HUMANGPT_OPERATOR"))
	}
	if operator == "" {
		if u, err := user.Current(); err == nil {
			operator = normalizeOSUsername(u.Username)
		}
	}
	if operator == "" {
		operator = "operator"
	}
	return &Client{
		baseURL:  baseURL,
		token:    token,
		operator: operator,
		http:     &http.Client{Timeout: 10 * time.Second},
		stream:   &http.Client{},
	}
}

// BaseURL returns the server URL without a trailing slash.
func (c *Client) BaseURL() string { return c.baseURL }

// Operator returns the operator name sent on claims and answers.
func (c *Client) Operator() string { return c.operator }

func (c *Client) doJSON(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return parseAPIError(resp.StatusCode, raw)
	}
	if out != nil && len(raw) > 0 {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func parseAPIError(status int, raw []byte) error {
	apiErr := &Error{Status: status}
	var doc struct {
		Error struct {
			Message string `json:"message"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &doc) == nil && (doc.Error.Message != "" || doc.Error.Code != "") {
		apiErr.Message = doc.Error.Message
		apiErr.Code = doc.Error.Code
		return apiErr
	}
	apiErr.Message = strings.TrimSpace(string(raw))
	return apiErr
}

// Meta fetches server status, models, and settings.
func (c *Client) Meta(ctx context.Context) (*Meta, error) {
	var m Meta
	if err := c.doJSON(ctx, http.MethodGet, "/api/meta", nil, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// ListOptions configures GET /api/requests filtering and pagination.
type ListOptions struct {
	Done     bool
	Search   string
	Status   string
	Endpoint string
	Limit    int
	Offset   int
}

// ListRequestsFiltered lists requests with optional status, endpoint, search, limit, and offset.
func (c *Client) ListRequestsFiltered(ctx context.Context, opts ListOptions) ([]RequestItem, error) {
	v := url.Values{}
	if opts.Done {
		v.Set("state", "done")
	}
	if opts.Search != "" {
		v.Set("q", opts.Search)
	}
	if opts.Status != "" {
		v.Set("status", opts.Status)
	}
	if opts.Endpoint != "" {
		v.Set("endpoint", opts.Endpoint)
	}
	if opts.Limit > 0 {
		v.Set("limit", strconv.Itoa(opts.Limit))
	}
	if opts.Offset > 0 {
		v.Set("offset", strconv.Itoa(opts.Offset))
	}
	path := "/api/requests"
	if enc := v.Encode(); enc != "" {
		path += "?" + enc
	}
	var out struct {
		Requests []RequestItem `json:"requests"`
	}
	if err := c.doJSON(ctx, http.MethodGet, path, nil, &out); err != nil {
		return nil, err
	}
	return out.Requests, nil
}

// ListRequests lists pending or finished requests.
func (c *Client) ListRequests(ctx context.Context, done bool, search string, limit int) ([]RequestItem, error) {
	return c.ListRequestsFiltered(ctx, ListOptions{Done: done, Search: search, Limit: limit})
}

// ClearHistory deletes all finished requests and returns how many were removed.
func (c *Client) ClearHistory(ctx context.Context) (int64, error) {
	var out struct {
		Deleted int64 `json:"deleted"`
	}
	if err := c.doJSON(ctx, http.MethodDelete, "/api/requests", nil, &out); err != nil {
		return 0, err
	}
	return out.Deleted, nil
}

// DiscardAllPending discards all pending requests and returns how many were released.
func (c *Client) DiscardAllPending(ctx context.Context) (int, error) {
	var out struct {
		Discarded int `json:"discarded"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/requests/discard-all", nil, &out); err != nil {
		return 0, err
	}
	return out.Discarded, nil
}

// GetRequest fetches the full detail for one request.
func (c *Client) GetRequest(ctx context.Context, id string) (*RequestDetail, error) {
	var d RequestDetail
	if err := c.doJSON(ctx, http.MethodGet, "/api/requests/"+url.PathEscape(id), nil, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// Claim marks a request as claimed by this operator.
func (c *Client) Claim(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/requests/"+url.PathEscape(id)+"/claim",
		map[string]string{"operator": c.operator}, nil)
}

// Delta pushes one live streaming text piece to a pending request.
func (c *Client) Delta(ctx context.Context, id, text string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/requests/"+url.PathEscape(id)+"/delta",
		map[string]string{"text": text}, nil)
}

// Answer submits the final reply for a pending request.
func (c *Client) Answer(ctx context.Context, id string, in AnswerInput) error {
	if strings.TrimSpace(in.Operator) == "" {
		in.Operator = c.operator
	}
	return c.doJSON(ctx, http.MethodPost, "/api/requests/"+url.PathEscape(id)+"/answer", in, nil)
}

// Discard discards a pending request (503 to the parked client).
func (c *Client) Discard(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/requests/"+url.PathEscape(id)+"/discard", nil, nil)
}

// Timeout forces a pending request to time out (504 to the parked client).
func (c *Client) Timeout(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/requests/"+url.PathEscape(id)+"/timeout", nil, nil)
}

// InjectError terminates a pending request with a custom HTTP/stream error.
func (c *Client) InjectError(ctx context.Context, id string, in ErrorInput) error {
	return c.doJSON(ctx, http.MethodPost, "/api/requests/"+url.PathEscape(id)+"/error", in, nil)
}

// Requeue puts a finished request back into the pending queue.
func (c *Client) Requeue(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodPost, "/api/requests/"+url.PathEscape(id)+"/requeue", nil, nil)
}

// ListTemplates returns all saved templates.
func (c *Client) ListTemplates(ctx context.Context) ([]Template, error) {
	var out struct {
		Templates []Template `json:"templates"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/templates", nil, &out); err != nil {
		return nil, err
	}
	return out.Templates, nil
}

// SaveTemplate creates or updates a template.
func (c *Client) SaveTemplate(ctx context.Context, name, body string) error {
	return c.doJSON(ctx, http.MethodPut, "/api/templates/"+url.PathEscape(name),
		map[string]string{"body": body}, nil)
}

// DeleteTemplate deletes a template.
func (c *Client) DeleteTemplate(ctx context.Context, name string) error {
	return c.doJSON(ctx, http.MethodDelete, "/api/templates/"+url.PathEscape(name), nil, nil)
}

// GetSettings returns the current stream settings.
func (c *Client) GetSettings(ctx context.Context) (*Settings, error) {
	var s Settings
	if err := c.doJSON(ctx, http.MethodGet, "/api/settings", nil, &s); err != nil {
		return nil, err
	}
	return &s, nil
}

// PutSettings saves stream settings and returns the stored values.
func (c *Client) PutSettings(ctx context.Context, s Settings) (*Settings, error) {
	var out Settings
	if err := c.doJSON(ctx, http.MethodPut, "/api/settings", s, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

func escapeModelID(id string) string {
	parts := strings.Split(id, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// ListModels returns the merged model catalog.
func (c *Client) ListModels(ctx context.Context) ([]ModelEntry, error) {
	var out struct {
		Models []ModelEntry `json:"models"`
	}
	if err := c.doJSON(ctx, http.MethodGet, "/api/models", nil, &out); err != nil {
		return nil, err
	}
	return out.Models, nil
}

// ModelSaveInput is the body of PUT /api/models/{id...}.
type ModelSaveInput struct {
	Description string          `json:"description"`
	Pricing     json.RawMessage `json:"pricing,omitempty"`
	Vision      *bool           `json:"vision,omitempty"`
	ToolUse     *bool           `json:"tool_use,omitempty"`
	MaxModelLen int             `json:"max_model_len,omitempty"`
}

// SaveModelWithOptions creates or updates a model's metadata and capabilities.
func (c *Client) SaveModelWithOptions(ctx context.Context, id string, in ModelSaveInput) error {
	return c.doJSON(ctx, http.MethodPut, "/api/models/"+escapeModelID(id), in, nil)
}

// SaveModel creates or updates a model's metadata.
func (c *Client) SaveModel(ctx context.Context, id, description string, pricing json.RawMessage) error {
	return c.SaveModelWithOptions(ctx, id, ModelSaveInput{Description: description, Pricing: pricing})
}

// DeleteModel deletes a stored model entry.
func (c *Client) DeleteModel(ctx context.Context, id string) error {
	return c.doJSON(ctx, http.MethodDelete, "/api/models/"+escapeModelID(id), nil, nil)
}

// ReloadRules reloads the active YAML rules file on the server.
func (c *Client) ReloadRules(ctx context.Context) (int, int, error) {
	var out struct {
		Rules     int `json:"rules"`
		AutoRules int `json:"auto_rules"`
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/rules/reload", nil, &out); err != nil {
		return 0, 0, err
	}
	return out.Rules, out.AutoRules, nil
}

// ExportRuleResult describes the outcome of exporting a request as a YAML rule on the server.
type ExportRuleResult struct {
	Path      string `json:"path"`
	Reloaded  bool   `json:"reloaded"`
	Rules     int    `json:"rules"`
	AutoRules int    `json:"auto_rules"`
}

// ExportRule appends an answered request as a YAML rule on the server.
func (c *Client) ExportRule(ctx context.Context, id, path string) (*ExportRuleResult, error) {
	var out ExportRuleResult
	in := map[string]string{}
	if strings.TrimSpace(path) != "" {
		in["path"] = path
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/requests/"+url.PathEscape(id)+"/export/rule", in, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ExportFixture saves an answered request as a replay fixture on the server.
func (c *Client) ExportFixture(ctx context.Context, id, dir string) (string, error) {
	var out struct {
		Dir string `json:"dir"`
	}
	in := map[string]string{}
	if strings.TrimSpace(dir) != "" {
		in["dir"] = dir
	}
	if err := c.doJSON(ctx, http.MethodPost, "/api/requests/"+url.PathEscape(id)+"/export/fixture", in, &out); err != nil {
		return "", err
	}
	return out.Dir, nil
}

// ResendRequest fires a /v1 request body against this server (for history replay/resend).
func (c *Client) ResendRequest(ctx context.Context, endpoint string, body json.RawMessage, apiKey string) (int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+endpoint, bytes.NewReader(body))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	if strings.TrimSpace(apiKey) != "" {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(apiKey))
	}
	resp, err := c.stream.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, nil
}

// Subscribe opens GET /api/events and emits events until ctx is canceled or
// the stream closes. Both channels close when reading stops.
func (c *Client) Subscribe(ctx context.Context) (<-chan Event, <-chan error) {
	events := make(chan Event, 32)
	errc := make(chan error, 1)

	go func() {
		defer close(events)
		defer close(errc)

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/events", nil)
		if err != nil {
			errc <- err
			return
		}
		if c.token != "" {
			req.Header.Set("Authorization", "Bearer "+c.token)
		}
		resp, err := c.stream.Do(req)
		if err != nil {
			if ctx.Err() == nil {
				errc <- err
			}
			return
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
			errc <- parseAPIError(resp.StatusCode, raw)
			return
		}

		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64*1024), 256*1024)
		var evName string
		var dataLines []string

		flush := func() bool {
			if evName == "" && len(dataLines) == 0 {
				return true
			}
			ev := Event{Type: evName}
			if raw := strings.Join(dataLines, "\n"); raw != "" {
				var parsed Event
				if json.Unmarshal([]byte(raw), &parsed) == nil {
					if parsed.Type != "" {
						ev.Type = parsed.Type
					}
					ev.ID = parsed.ID
					ev.State = parsed.State
				}
			}
			evName = ""
			dataLines = nil
			if ev.Type == "" {
				return true
			}
			select {
			case events <- ev:
				return true
			case <-ctx.Done():
				return false
			}
		}

		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				if !flush() {
					return
				}
				continue
			}
			if strings.HasPrefix(line, ":") {
				continue
			}
			if v, ok := strings.CutPrefix(line, "event:"); ok {
				evName = strings.TrimSpace(v)
			} else if v, ok := strings.CutPrefix(line, "data:"); ok {
				dataLines = append(dataLines, strings.TrimSpace(v))
			}
		}
		if err := sc.Err(); err != nil && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			errc <- err
			return
		}
		if ctx.Err() == nil {
			errc <- io.EOF
		}
	}()

	return events, errc
}
