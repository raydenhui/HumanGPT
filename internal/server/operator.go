package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/queue"
	"github.com/raydenhui/HumanGPT/internal/replay"
	"github.com/raydenhui/HumanGPT/internal/rules"
	"github.com/raydenhui/HumanGPT/internal/store"
)

func (s *Server) operatorRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/meta", s.apiMeta)
	mux.HandleFunc("GET /api/events", s.apiEvents)
	mux.HandleFunc("GET /api/requests", s.apiListRequests)
	mux.HandleFunc("DELETE /api/requests", s.apiClearHistory)
	mux.HandleFunc("POST /api/requests/discard-all", s.apiDiscardAll)
	mux.HandleFunc("GET /api/requests/{id}", s.apiGetRequest)
	mux.HandleFunc("POST /api/requests/{id}/claim", s.apiClaim)
	mux.HandleFunc("POST /api/requests/{id}/delta", s.apiDelta)
	mux.HandleFunc("POST /api/requests/{id}/answer", s.apiAnswer)
	mux.HandleFunc("POST /api/requests/{id}/error", s.apiError)
	mux.HandleFunc("POST /api/requests/{id}/discard", s.apiRelease(store.StateDiscarded))
	mux.HandleFunc("POST /api/requests/{id}/timeout", s.apiRelease(store.StateTimedOut))
	mux.HandleFunc("POST /api/requests/{id}/requeue", s.apiRequeue)
	mux.HandleFunc("POST /api/requests/{id}/export/rule", s.apiExportRule)
	mux.HandleFunc("POST /api/requests/{id}/export/fixture", s.apiExportFixture)
	mux.HandleFunc("GET /api/templates", s.apiListTemplates)
	mux.HandleFunc("PUT /api/templates/{name}", s.apiSaveTemplate)
	mux.HandleFunc("DELETE /api/templates/{name}", s.apiDeleteTemplate)
	mux.HandleFunc("GET /api/settings", s.apiGetSettings)
	mux.HandleFunc("PUT /api/settings", s.apiPutSettings)
	mux.HandleFunc("POST /api/rules/reload", s.apiReloadRules)
	mux.HandleFunc("GET /api/models", s.apiListModels)
	mux.HandleFunc("PUT /api/models/{id...}", s.apiSaveModel)
	mux.HandleFunc("DELETE /api/models/{id...}", s.apiDeleteModel)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, openai.NewError(http.StatusNotFound, "invalid_request_error", "unknown_url",
			"Unknown operator API URL: %s %s", r.Method, r.URL.Path))
	})
}

// decode reads an optional JSON body into v. An empty body is fine.
func decode(r *http.Request, v any) *openai.APIError {
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBodyBytes))
	if err != nil {
		return openai.BadJSON()
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return openai.NewError(http.StatusBadRequest, "invalid_request_error", "", "Invalid JSON body: %v", err)
	}
	return nil
}

func badRequest(w http.ResponseWriter, format string, args ...any) {
	writeError(w, openai.NewError(http.StatusBadRequest, "invalid_request_error", "invalid_request", format, args...))
}

// ---------------------------------------------------------------- meta

// Meta is the operator UI's header data.
type Meta struct {
	Version       string       `json:"version"`
	APIBaseURL    string       `json:"api_base_url"`
	Pending       int          `json:"pending"`
	Models        []ModelEntry `json:"models"`
	Settings      Settings     `json:"settings"`
	APIKeyMode    string       `json:"api_key_mode"`
	TimeoutS      int          `json:"request_timeout_s"`
	OperatorCount int          `json:"operators"`
	AutoRules     int          `json:"auto_rules"`
	RulesFile     string       `json:"rules_file,omitempty"`
	RecordDir     string       `json:"record_dir,omitempty"`
	RulesPaused   bool         `json:"rules_paused"`
}

func (s *Server) apiMeta(w http.ResponseWriter, r *http.Request) {
	pending, _ := s.store.CountPending()
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	mode := "any"
	if s.effectiveAPIKey() != "" {
		mode = "fixed"
	}
	st := s.settings()
	writeJSON(w, http.StatusOK, Meta{
		Version: s.version, APIBaseURL: fmt.Sprintf("%s://%s/v1", scheme, r.Host), Pending: pending,
		Models: s.Catalog(), Settings: st, APIKeyMode: mode,
		TimeoutS: int(s.queue.Timeout().Seconds()), OperatorCount: s.hub.Subscribers(),
		AutoRules: s.currentRules().AutoCount(), RulesFile: s.cfg.RulesFile,
		RecordDir: s.cfg.RecordDir, RulesPaused: st.RulesPaused,
	})
}

// ---------------------------------------------------------------- requests

// RequestItem is a request in a list: the row plus a few summary fields.
type RequestItem struct {
	*store.Request
	Snippet      string   `json:"snippet"`
	Tools        []string `json:"tools"`
	Images       int      `json:"images"`
	PromptTokens int      `json:"prompt_tokens"`
	LiveClient   bool     `json:"live_client"`
}

func toItem(r *store.Request) RequestItem {
	var sum openai.Summary
	_ = json.Unmarshal(r.Summary, &sum)
	item := RequestItem{Request: r, Snippet: sum.Snippet, Images: sum.Images, PromptTokens: sum.PromptTokens, Tools: []string{}}
	for _, t := range sum.Tools {
		item.Tools = append(item.Tools, t.Name)
	}
	return item
}

func (s *Server) apiListRequests(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	if offset < 0 {
		offset = 0
	}
	f := store.ListFilter{
		Pending:  q.Get("state") != "done",
		Limit:    limit,
		Offset:   offset,
		Search:   q.Get("q"),
		Status:   strings.TrimSpace(q.Get("status")),
		Endpoint: strings.TrimSpace(q.Get("endpoint")),
	}
	rows, err := s.store.ListRequests(f)
	if err != nil {
		storeError(w, err)
		return
	}
	items := make([]RequestItem, 0, len(rows))
	for _, row := range rows {
		it := toItem(row)
		if row.State == store.StatePending {
			it.LiveClient = s.queue.HasWaiter(row.ID)
		}
		items = append(items, it)
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": items})
}

func (s *Server) apiClearHistory(w http.ResponseWriter, _ *http.Request) {
	deleted, err := s.store.DeleteFinishedRequests()
	if err != nil {
		storeError(w, err)
		return
	}
	s.hub.Publish(queue.Event{Type: "request.updated"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "deleted": deleted})
}

func (s *Server) apiDiscardAll(w http.ResponseWriter, _ *http.Request) {
	discarded, err := s.queue.DiscardAll()
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "discarded": discarded})
}

// RequestDetail is everything the operator needs to answer one request.
type RequestDetail struct {
	Request    RequestItem       `json:"request"`
	Summary    openai.Summary    `json:"summary"`
	Body       json.RawMessage   `json:"body"`
	Response   json.RawMessage   `json:"response"`
	Answer     json.RawMessage   `json:"answer"`
	Emitted    string            `json:"emitted"`
	Suggestion *rules.Suggestion `json:"suggestion,omitempty"`
}

func (s *Server) apiGetRequest(w http.ResponseWriter, r *http.Request) {
	row, err := s.store.GetRequest(r.PathValue("id"))
	if err != nil {
		storeError(w, err)
		return
	}
	it := toItem(row)
	if row.State == store.StatePending {
		it.LiveClient = s.queue.HasWaiter(row.ID)
	}
	d := RequestDetail{Request: it, Body: row.Body, Response: json.RawMessage("null"), Answer: json.RawMessage("null")}
	_ = json.Unmarshal(row.Summary, &d.Summary)
	if resp, err := s.store.GetResponse(row.ID); err == nil {
		d.Response, d.Answer = resp.Body, resp.Answer
	}
	if row.State == store.StatePending {
		d.Emitted = s.queue.Emitted(row.ID)
		if eng := s.currentRules(); eng != nil && !s.settings().RulesPaused {
			probe := &openai.Request{Endpoint: row.Endpoint, Model: row.Model, Summary: d.Summary}
			if res := eng.MatchSuggest(probe); res != nil && res.Mode == rules.ModeSuggest {
				d.Suggestion = res.Suggestion
			}
		}
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Server) apiClaim(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Operator string `json:"operator"`
	}
	if e := decode(r, &in); e != nil {
		writeError(w, e)
		return
	}
	if strings.TrimSpace(in.Operator) == "" {
		in.Operator = "anonymous"
	}
	if err := s.queue.Claim(r.PathValue("id"), in.Operator); err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiDelta(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text *string `json:"text"`
	}
	if e := decode(r, &in); e != nil {
		writeError(w, e)
		return
	}
	if in.Text == nil {
		badRequest(w, "text is required")
		return
	}
	if err := s.queue.Delta(r.PathValue("id"), *in.Text); err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// AnswerInput is the body of POST /api/requests/{id}/answer.
type AnswerInput struct {
	Operator     string          `json:"operator"`
	Text         string          `json:"text"`
	Reasoning    string          `json:"reasoning"`
	Refusal      string          `json:"refusal"`
	ToolCalls    []ToolCallInput `json:"tool_calls"`
	FinishReason string          `json:"finish_reason"`
	ChunkDelayMS int             `json:"chunk_delay_ms"`
	StreamMode   string          `json:"stream_mode"`
}

// ToolCallInput is one tool call. Arguments may be a JSON string or a JSON
// object; both end up as the arguments string the client receives.
type ToolCallInput struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

func (in AnswerInput) toAnswer() (openai.Answer, error) {
	a := openai.Answer{Text: in.Text, Reasoning: in.Reasoning, Refusal: in.Refusal, FinishReason: in.FinishReason}
	for i, c := range in.ToolCalls {
		args := strings.TrimSpace(string(c.Arguments))
		if strings.HasPrefix(args, `"`) {
			var s string
			if err := json.Unmarshal(c.Arguments, &s); err != nil {
				return a, fmt.Errorf("tool_calls.%d.arguments: %v", i, err)
			}
			args = s
		}
		if args == "null" {
			args = ""
		}
		a.ToolCalls = append(a.ToolCalls, openai.ToolCall{ID: c.ID, Name: c.Name, Arguments: args})
	}
	return a, a.Normalize()
}

func (s *Server) apiAnswer(w http.ResponseWriter, r *http.Request) {
	var in AnswerInput
	if e := decode(r, &in); e != nil {
		writeError(w, e)
		return
	}
	if in.StreamMode != "" && !openai.ValidMode(in.StreamMode) {
		badRequest(w, "stream_mode must be word-chunk, char-chunk, or once")
		return
	}
	row, err := s.store.GetRequest(r.PathValue("id"))
	if err != nil {
		storeError(w, err)
		return
	}
	if row.State != store.StatePending {
		storeError(w, store.ErrNotPending)
		return
	}
	// Words already streamed belong to the answer even if the final body
	// left them out (for example, the operator typed, then chose a tool call).
	if emitted := s.queue.Emitted(row.ID); in.Text == "" && emitted != "" {
		in.Text = emitted
	}
	answer, err := in.toAnswer()
	if err != nil {
		badRequest(w, "%s", err.Error())
		return
	}
	var sum openai.Summary
	_ = json.Unmarshal(row.Summary, &sum)
	meta := openai.Meta{
		RequestID: row.ID, Model: row.Model, PromptTokens: sum.PromptTokens,
		Created: int64(row.CreatedAt), ToolChoice: sum.ToolChoice,
		PreviousResponseID: previousResponseIDFromBody(row.Endpoint, row.Body),
		ParallelToolCalls:  parallelToolCallsFromBody(row.Body),
	}
	envelope := s.buildEnvelope(row.Endpoint, meta, answer)
	operator := strings.TrimSpace(in.Operator)
	if operator == "" {
		operator = "anonymous"
	}
	if err := s.queue.AnswerWithOptions(row.ID, operator, row.Stream, answer, envelope, in.ChunkDelayMS, in.StreamMode); err != nil {
		storeError(w, err)
		return
	}
	if s.recorder != nil {
		_ = s.recorder.Record(row.ID, row.Endpoint, row.Model, sum, answer)
	}
	state := store.StateAnswered
	if row.Stream {
		state = store.StateStreamed
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "request_id": row.ID, "state": state, "response": envelope})
}

func (s *Server) apiError(w http.ResponseWriter, r *http.Request) {
	var in openai.InjectError
	if e := decode(r, &in); e != nil {
		writeError(w, e)
		return
	}
	if in.Status != 0 && (in.Status < 400 || in.Status > 599) {
		badRequest(w, "status must be between 400 and 599")
		return
	}
	if err := s.queue.Fail(r.PathValue("id"), &in); err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": store.StateErrored})
}

func (s *Server) apiRelease(state string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := s.queue.Release(r.PathValue("id"), state); err != nil {
			storeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": state})
	}
}

func (s *Server) apiRequeue(w http.ResponseWriter, r *http.Request) {
	if err := s.queue.Requeue(r.PathValue("id")); err != nil {
		if !errors.Is(err, store.ErrNotFound) && !errors.Is(err, store.ErrNotPending) {
			writeError(w, openai.NewError(http.StatusConflict, "invalid_request_error", "request_pending", "%s", err.Error()))
			return
		}
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "state": store.StatePending})
}

func (s *Server) loadSavedRequestAnswer(id string) (*store.Request, openai.Summary, openai.Answer, error) {
	var sum openai.Summary
	var ans openai.Answer
	row, err := s.store.GetRequest(id)
	if err != nil {
		return nil, sum, ans, err
	}
	resp, err := s.store.GetResponse(row.ID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, sum, ans, errors.New("request has no saved answer to export")
		}
		return nil, sum, ans, err
	}
	if err := json.Unmarshal(row.Summary, &sum); err != nil {
		return nil, sum, ans, err
	}
	if err := json.Unmarshal(resp.Answer, &ans); err != nil {
		return nil, sum, ans, err
	}
	return row, sum, ans, nil
}

func (s *Server) apiExportRule(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if e := decode(r, &in); e != nil {
		writeError(w, e)
		return
	}
	row, sum, ans, err := s.loadSavedRequestAnswer(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			storeError(w, err)
			return
		}
		badRequest(w, "%s", err.Error())
		return
	}
	target := strings.TrimSpace(in.Path)
	if target == "" {
		target = strings.TrimSpace(s.cfg.RulesFile)
	}
	if target == "" {
		target = "humangpt-rules.yaml"
	}
	if err := rules.AppendRuleToFile(target, row.ID, row.Endpoint, row.Model, sum, ans); err != nil {
		badRequest(w, "%s", err.Error())
		return
	}
	reloaded := false
	total, auto := 0, 0
	if cfgPath := strings.TrimSpace(s.cfg.RulesFile); cfgPath != "" && filepath.Clean(target) == filepath.Clean(cfgPath) {
		if t, a, reloadErr := s.reloadRules(); reloadErr == nil {
			reloaded = true
			total, auto = t, a
			s.hub.Publish(queue.Event{Type: "settings.updated"})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "path": target, "reloaded": reloaded, "rules": total, "auto_rules": auto,
	})
}

func (s *Server) apiExportFixture(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Dir string `json:"dir"`
	}
	if e := decode(r, &in); e != nil {
		writeError(w, e)
		return
	}
	row, sum, ans, err := s.loadSavedRequestAnswer(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			storeError(w, err)
			return
		}
		badRequest(w, "%s", err.Error())
		return
	}
	dir := strings.TrimSpace(in.Dir)
	if dir == "" {
		dir = strings.TrimSpace(s.cfg.RecordDir)
	}
	if dir == "" {
		dir = "fixtures"
	}
	rec := s.recorder
	if rec == nil || filepath.Clean(dir) != filepath.Clean(s.cfg.RecordDir) {
		rec, err = replay.NewRecorder(dir)
		if err != nil {
			badRequest(w, "%s", err.Error())
			return
		}
	}
	if err := rec.Record(row.ID, row.Endpoint, row.Model, sum, ans); err != nil {
		badRequest(w, "%s", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "dir": dir})
}

// ---------------------------------------------------------------- templates

func (s *Server) apiListTemplates(w http.ResponseWriter, _ *http.Request) {
	ts, err := s.store.ListTemplates()
	if err != nil {
		storeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"templates": ts})
}

func (s *Server) apiSaveTemplate(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Body string `json:"body"`
	}
	if e := decode(r, &in); e != nil {
		writeError(w, e)
		return
	}
	if err := s.store.SaveTemplate(r.PathValue("name"), in.Body); err != nil {
		badRequest(w, "%s", err.Error())
		return
	}
	s.hub.Publish(queue.Event{Type: "templates.updated"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiDeleteTemplate(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteTemplate(r.PathValue("name")); err != nil {
		storeError(w, err)
		return
	}
	s.hub.Publish(queue.Event{Type: "templates.updated"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- settings

func (s *Server) apiGetSettings(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.settings())
}

func (s *Server) apiPutSettings(w http.ResponseWriter, r *http.Request) {
	cur := s.settings()
	in := cur
	if e := decode(r, &in); e != nil {
		writeError(w, e)
		return
	}
	if !openai.ValidMode(in.StreamMode) {
		badRequest(w, "stream_mode must be word-chunk, char-chunk, or once")
		return
	}
	if in.ChunkDelayMS < 0 || in.ChunkDelayMS > 10000 {
		badRequest(w, "stream_chunk_delay_ms must be between 0 and 10000")
		return
	}
	if in.CharGraceMS < 0 || in.CharGraceMS > 10000 {
		badRequest(w, "char_grace_ms must be between 0 and 10000")
		return
	}
	if in.RequestTimeoutS < 0 || in.RequestTimeoutS > 86400 {
		badRequest(w, "request_timeout_s must be between 0 and 86400")
		return
	}
	if in.Theme == "" {
		in.Theme = cur.Theme
	}
	if !ValidTheme(in.Theme) {
		badRequest(w, "theme must be dark, light, or high-contrast")
		return
	}
	in.APIKey = strings.TrimSpace(in.APIKey)
	_ = s.store.SetSetting(settingStreamMode, in.StreamMode)
	_ = s.store.SetSetting(settingChunkDelay, strconv.Itoa(in.ChunkDelayMS))
	_ = s.store.SetSetting(settingCharGrace, strconv.Itoa(in.CharGraceMS))
	if in.RequestTimeoutS != cur.RequestTimeoutS {
		_ = s.store.SetSetting(settingRequestTimeoutS, strconv.Itoa(in.RequestTimeoutS))
		s.queue.SetTimeout(time.Duration(in.RequestTimeoutS) * time.Second)
	}
	_ = s.store.SetSetting(settingTheme, in.Theme)
	_ = s.store.SetSetting(settingBell, strconv.FormatBool(in.Bell))
	_ = s.store.SetSetting(settingRulesPaused, strconv.FormatBool(in.RulesPaused))
	if in.APIKey != cur.APIKey {
		_ = s.store.SetSetting(settingAPIKey, in.APIKey)
	}
	s.hub.Publish(queue.Event{Type: "settings.updated"})
	writeJSON(w, http.StatusOK, s.settings())
}

func (s *Server) apiReloadRules(w http.ResponseWriter, _ *http.Request) {
	total, auto, err := s.reloadRules()
	if err != nil {
		badRequest(w, "%s", err.Error())
		return
	}
	s.hub.Publish(queue.Event{Type: "settings.updated"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "rules": total, "auto_rules": auto})
}

// ---------------------------------------------------------------- models

func (s *Server) apiListModels(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"models": s.Catalog()})
}

func (s *Server) apiSaveModel(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Description string          `json:"description"`
		Pricing     json.RawMessage `json:"pricing"`
		Vision      *bool           `json:"vision"`
		ToolUse     *bool           `json:"tool_use"`
		MaxModelLen int             `json:"max_model_len"`
	}
	if e := decode(r, &in); e != nil {
		writeError(w, e)
		return
	}
	if in.MaxModelLen < 0 {
		badRequest(w, "max_model_len must be >= 0")
		return
	}
	pricing := strings.TrimSpace(string(in.Pricing))
	if pricing == "null" {
		pricing = ""
	}
	if pricing != "" && !json.Valid([]byte(pricing)) {
		badRequest(w, "pricing must be JSON")
		return
	}
	if err := s.store.SaveModelMeta(store.ModelMeta{
		ID:          r.PathValue("id"),
		Description: in.Description,
		Pricing:     pricing,
		Vision:      in.Vision,
		ToolUse:     in.ToolUse,
		MaxModelLen: in.MaxModelLen,
	}); err != nil {
		badRequest(w, "%s", err.Error())
		return
	}
	s.hub.Publish(queue.Event{Type: "models.updated"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) apiDeleteModel(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteModelMeta(r.PathValue("id")); err != nil {
		storeError(w, err)
		return
	}
	s.hub.Publish(queue.Event{Type: "models.updated"})
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- events

func (s *Server) apiEvents(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, openai.NewError(http.StatusInternalServerError, "server_error", "", "streaming is not supported"))
		return
	}
	events, cancel := s.hub.Subscribe()
	defer cancel()
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, openai.EventFrame("hello", map[string]any{"version": s.version}))
	flusher.Flush()

	keepalive := time.NewTicker(s.cfg.SSEKeepalive)
	defer keepalive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case e, ok := <-events:
			if !ok {
				return
			}
			if _, err := io.WriteString(w, openai.EventFrame(e.Type, e)); err != nil {
				return
			}
			flusher.Flush()
		case <-keepalive.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
