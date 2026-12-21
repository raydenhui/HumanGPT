package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/queue"
	"github.com/raydenhui/HumanGPT/internal/rules"
	"github.com/raydenhui/HumanGPT/internal/store"
)

const maxBodyBytes = 64 << 20 // base64 images can be large

func (s *Server) handleEmbeddings(w http.ResponseWriter, r *http.Request) {
	raw, apiErr := readBody(w, r)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	req, apiErr := openai.ParseEmbeddings(raw)
	if apiErr != nil {
		writeError(w, apiErr)
		return
	}
	writeJSON(w, http.StatusOK, openai.BuildEmbeddings(req))
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, *openai.APIError) {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return nil, openai.NewError(http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large",
				"The request body is larger than %d bytes", maxBodyBytes)
		}
		return nil, openai.BadJSON()
	}
	return raw, nil
}

func (s *Server) getResponse(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	reqID, ok := openai.RequestIDFromResponseID(id)
	if !ok {
		writeError(w, openai.ResponseNotFound(id))
		return
	}
	reqRow, err := s.store.GetRequest(reqID)
	if err != nil || reqRow.Endpoint != openai.EndpointResponses {
		writeError(w, openai.ResponseNotFound(id))
		return
	}
	resp, err := s.store.GetResponse(reqID)
	if err != nil {
		writeError(w, openai.ResponseNotFound(id))
		return
	}
	writeRawJSON(w, http.StatusOK, resp.Body)
}

func (s *Server) deleteResponse(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	reqID, ok := openai.RequestIDFromResponseID(id)
	if !ok {
		writeError(w, openai.ResponseNotFound(id))
		return
	}
	reqRow, err := s.store.GetRequest(reqID)
	if err != nil || reqRow.Endpoint != openai.EndpointResponses {
		writeError(w, openai.ResponseNotFound(id))
		return
	}
	if err := s.store.DeleteResponse(reqID); err != nil {
		writeError(w, openai.ResponseNotFound(id))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"id":      id,
		"object":  "response.deleted",
		"deleted": true,
	})
}

func previousResponseIDFromBody(endpoint string, body []byte) string {
	if endpoint != openai.EndpointResponses || len(body) == 0 {
		return ""
	}
	var doc struct {
		PreviousResponseID string `json:"previous_response_id"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return ""
	}
	return strings.TrimSpace(doc.PreviousResponseID)
}

func parallelToolCallsFromBody(body []byte) *bool {
	if len(body) == 0 {
		return nil
	}
	var doc struct {
		ParallelToolCalls *bool `json:"parallel_tool_calls"`
	}
	if json.Unmarshal(body, &doc) != nil {
		return nil
	}
	return doc.ParallelToolCalls
}

func (s *Server) expandPreviousResponse(req *openai.Request) (string, *openai.APIError) {
	if req.Endpoint != openai.EndpointResponses {
		return "", nil
	}
	prevID, _ := req.Body["previous_response_id"].(string)
	prevID = strings.TrimSpace(prevID)
	if prevID == "" {
		return "", nil
	}

	const maxDepth = 50
	visited := map[string]bool{}
	type link struct {
		req  *openai.Request
		resp *store.Response
	}
	var chain []link
	curID := prevID
	for depth := 0; curID != "" && depth < maxDepth; depth++ {
		if visited[curID] {
			break
		}
		visited[curID] = true
		reqID, ok := openai.RequestIDFromResponseID(curID)
		if !ok {
			if depth == 0 {
				return "", openai.ResponseNotFound(prevID)
			}
			break
		}
		prevRow, err := s.store.GetRequest(reqID)
		if err != nil || prevRow.Endpoint != openai.EndpointResponses {
			if depth == 0 {
				return "", openai.ResponseNotFound(prevID)
			}
			break
		}
		prevResp, err := s.store.GetResponse(reqID)
		if err != nil {
			if depth == 0 {
				return "", openai.ResponseNotFound(prevID)
			}
			break
		}
		parsedPrev, apiErr := openai.ParseResponses(prevRow.Body)
		if apiErr != nil {
			if depth == 0 {
				return "", openai.ResponseNotFound(prevID)
			}
			break
		}
		chain = append(chain, link{req: parsedPrev, resp: prevResp})
		nextID, _ := parsedPrev.Body["previous_response_id"].(string)
		curID = strings.TrimSpace(nextID)
	}

	var prior []openai.Message
	for i := len(chain) - 1; i >= 0; i-- {
		for _, m := range chain[i].req.Summary.Messages {
			prior = append(prior, m)
		}
		var ans openai.Answer
		if json.Unmarshal(chain[i].resp.Answer, &ans) == nil {
			text := ans.Text
			if text == "" && ans.Refusal != "" {
				text = ans.Refusal
			}
			if text != "" || len(ans.ToolCalls) > 0 {
				prior = append(prior, openai.Message{
					Role:      "assistant",
					Text:      text,
					ToolCalls: ans.ToolCalls,
				})
			}
		}
	}
	if len(prior) > 0 {
		// Keep current system/developer instructions at the very front, then prior turns, then new turns.
		var curSys, curRest []openai.Message
		for _, m := range req.Summary.Messages {
			if (m.Role == "system" || m.Role == "developer") && len(curRest) == 0 {
				curSys = append(curSys, m)
			} else {
				curRest = append(curRest, m)
			}
		}
		merged := make([]openai.Message, 0, len(curSys)+len(prior)+len(curRest))
		merged = append(merged, curSys...)
		merged = append(merged, prior...)
		merged = append(merged, curRest...)
		req.Summary.Messages = merged
		extraToks := 0
		for _, m := range prior {
			if m.Text != "" {
				extraToks += openai.Tokens(m.Text)
			}
			for _, tc := range m.ToolCalls {
				extraToks += openai.Tokens(tc.Name + tc.Arguments)
			}
		}
		req.Summary.PromptTokens += extraToks
	}
	return prevID, nil
}

func (s *Server) handleV1(parse func([]byte) (*openai.Request, *openai.APIError)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, apiErr := readBody(w, r)
		if apiErr != nil {
			writeError(w, apiErr)
			return
		}
		req, apiErr := parse(raw)
		if apiErr != nil {
			writeError(w, apiErr)
			return
		}
		prevID, apiErr := s.expandPreviousResponse(req)
		if apiErr != nil {
			writeError(w, apiErr)
			return
		}
		_ = prevID

		cfgSettings := s.settings()
		mode := req.StreamMode
		if mode == "" {
			mode = cfgSettings.StreamMode
		}
		var compact bytes.Buffer
		if json.Compact(&compact, raw) != nil {
			compact.Reset()
			compact.Write(raw)
		}
		summary, _ := json.Marshal(req.Summary)
		row := &store.Request{
			ID: openai.NewRequestID(), Endpoint: req.Endpoint, Model: req.Model,
			Body: compact.Bytes(), Summary: summary, Stream: req.Stream, StreamMode: mode,
		}

		if s.player != nil {
			if ans, ok := s.player.Match(req); ok {
				s.serveImmediateAnswer(w, r, req, row, *ans, "replay", 0)
				return
			}
		}

		if eng := s.currentRules(); eng != nil && !cfgSettings.RulesPaused {
			res := eng.Match(req)
			if res != nil && res.Mode == rules.ModeAuto {
				if res.DelayMS > 0 {
					select {
					case <-time.After(time.Duration(res.DelayMS) * time.Millisecond):
					case <-r.Context().Done():
						return
					}
				}
				if res.Error != nil {
					s.serveImmediateError(w, req, row, res.Error)
					return
				}
				if res.Answer != nil {
					s.serveImmediateAnswer(w, r, req, row, *res.Answer, "rule:"+res.RuleName, res.ChunkDelayMS)
					return
				}
			}
			if res == nil {
				switch eng.UnmatchedMode() {
				case rules.UnmatchedError:
					s.serveImmediateError(w, req, row, &openai.InjectError{
						Status:  http.StatusServiceUnavailable,
						Type:    "api_connection_error",
						Code:    "no_matching_rule",
						Message: "No matching rule for request",
					})
					return
				case rules.UnmatchedDefault:
					ans := openai.Answer{Text: eng.DefaultReply()}
					_ = ans.Normalize()
					s.serveImmediateAnswer(w, r, req, row, ans, "rule:default", 0)
					return
				}
			}
		}

		waiter, err := s.queue.Submit(row)
		if err != nil {
			writeError(w, openai.NewError(http.StatusInternalServerError, "server_error", "", "could not queue the request: %v", err))
			return
		}
		if req.Stream {
			s.serveStream(w, r, req, row, waiter)
			return
		}
		s.serveJSON(w, r, row.ID, waiter)
	}
}

func (s *Server) serveImmediateAnswer(
	w http.ResponseWriter,
	r *http.Request,
	req *openai.Request,
	row *store.Request,
	ans openai.Answer,
	operator string,
	chunkDelayMS int,
) {
	if err := s.store.CreateRequest(row); err != nil {
		writeError(w, openai.NewError(http.StatusInternalServerError, "server_error", "", "could not store request: %v", err))
		return
	}
	meta := openai.Meta{
		RequestID: row.ID, Model: row.Model, PromptTokens: req.Summary.PromptTokens,
		Created: int64(row.CreatedAt), ToolChoice: req.Summary.ToolChoice,
		PreviousResponseID: previousResponseIDFromBody(row.Endpoint, row.Body),
		ParallelToolCalls:  parallelToolCallsFromBody(row.Body),
	}
	env := s.buildEnvelope(row.Endpoint, meta, ans)
	body, _ := json.Marshal(env)
	ansBytes, _ := json.Marshal(ans)
	state := store.StateAnswered
	if req.Stream {
		state = store.StateStreamed
	}
	_ = s.store.Complete(row.ID, state, operator, &store.Response{Body: body, Answer: ansBytes, FinishReason: ans.FinishReason})
	s.hub.Publish(queue.Event{Type: "request.updated", ID: row.ID, State: state})

	if !req.Stream {
		writeRawJSON(w, http.StatusOK, body)
		return
	}
	delay := time.Duration(chunkDelayMS) * time.Millisecond
	if delay == 0 {
		delay = time.Duration(s.settings().ChunkDelayMS) * time.Millisecond
	}
	sw := newSSEWriter(w)
	enc := openai.NewStream(req.Endpoint, meta, req.IncludeUsage)
	if delay > 0 && ans.Text != "" && !(req.Endpoint == openai.EndpointResponses && ans.Reasoning != "") {
		if !streamChunks(r.Context(), sw, enc, ans.Text, row.StreamMode, delay) {
			return
		}
	}
	sw.write(enc.Finish(env, ans))
}

func (s *Server) serveImmediateError(w http.ResponseWriter, req *openai.Request, row *store.Request, inj *openai.InjectError) {
	if s.store.CreateRequest(row) == nil {
		_ = s.store.Release(row.ID, store.StateErrored)
		s.hub.Publish(queue.Event{Type: "request.updated", ID: row.ID, State: store.StateErrored})
	}
	if req.Stream && inj.DropMidStream {
		meta := openai.Meta{
			RequestID: row.ID, Model: row.Model, PromptTokens: req.Summary.PromptTokens,
			Created: int64(row.CreatedAt), ToolChoice: req.Summary.ToolChoice,
		}
		enc := openai.NewStream(req.Endpoint, meta, req.IncludeUsage)
		sw := newSSEWriter(w)
		sw.write(enc.Delta("..."))
		panic(http.ErrAbortHandler)
	}
	writeInjectedHTTPError(w, inj)
}

func writeInjectedHTTPError(w http.ResponseWriter, inj *openai.InjectError) {
	if inj.RetryAfterS > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(inj.RetryAfterS))
	}
	writeError(w, inj.ToAPIError())
}

// serveJSON waits for the outcome and sends the envelope or the error.
func (s *Server) serveJSON(w http.ResponseWriter, r *http.Request, id string, waiter *queue.Waiter) {
	for {
		if _, out := waiter.Drain(); out != nil {
			if out.Answered() {
				writeRawJSON(w, http.StatusOK, out.Body)
				return
			}
			if out.InjectErr != nil {
				writeInjectedHTTPError(w, out.InjectErr)
				return
			}
			writeError(w, out.Err(s.queue.Timeout()))
			return
		}
		select {
		case <-waiter.C():
		case <-r.Context().Done():
			if waiter.Ended() {
				continue // the outcome raced the disconnect; try to send it
			}
			_ = s.queue.Release(id, store.StateCancelled)
			return
		}
	}
}

type sseWriter struct {
	w       http.ResponseWriter
	flusher http.Flusher
	started bool
}

func newSSEWriter(w http.ResponseWriter) *sseWriter {
	f, _ := w.(http.Flusher)
	return &sseWriter{w: w, flusher: f}
}

func (sw *sseWriter) write(frames []string) bool {
	if len(frames) == 0 {
		return true
	}
	if !sw.started {
		h := sw.w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-cache")
		h.Set("Connection", "keep-alive")
		h.Set("X-Accel-Buffering", "no")
		sw.w.WriteHeader(http.StatusOK)
		sw.started = true
	}
	for _, f := range frames {
		if _, err := io.WriteString(sw.w, f); err != nil {
			return false
		}
	}
	if sw.flusher != nil {
		sw.flusher.Flush()
	}
	return true
}

// serveStream sends live deltas and then the final frames. The status line
// goes out with the first frame, so a request that ends without an answer
// before any frame gets the same JSON error as a non-streaming call. After
// that, an error is sent as the last SSE frame.
func (s *Server) serveStream(w http.ResponseWriter, r *http.Request, req *openai.Request, row *store.Request, waiter *queue.Waiter) {
	meta := openai.Meta{
		RequestID: row.ID, Model: row.Model, PromptTokens: req.Summary.PromptTokens,
		Created: int64(row.CreatedAt), ToolChoice: req.Summary.ToolChoice,
		PreviousResponseID: previousResponseIDFromBody(row.Endpoint, row.Body),
		ParallelToolCalls:  parallelToolCallsFromBody(row.Body),
	}
	enc := openai.NewStream(req.Endpoint, meta, req.IncludeUsage)
	delay := time.Duration(s.settings().ChunkDelayMS) * time.Millisecond
	sw := newSSEWriter(w)
	var emitted strings.Builder

	for {
		deltas, out := waiter.Drain()
		// CharBuffer in the TUI already waits ChunkDelayMS before flushing each delta;
		// sleeping here again would double-delay live char-chunk output.
		liveDelay := delay
		if row.StreamMode == openai.ModeCharChunk || s.settings().StreamMode == openai.ModeCharChunk {
			liveDelay = 0
		}
		for _, d := range deltas {
			emitted.WriteString(d)
			if !sw.write(enc.Delta(d)) {
				_ = s.queue.Release(row.ID, store.StateCancelled)
				return
			}
			if liveDelay > 0 {
				select {
				case <-time.After(liveDelay):
				case <-r.Context().Done():
					_ = s.queue.Release(row.ID, store.StateCancelled)
					return
				}
			}
		}
		if out != nil {
			switch {
			case out.Answered():
				effMode := row.StreamMode
				if openai.ValidMode(out.StreamMode) {
					effMode = out.StreamMode
				}
				effDelay := delay
				if out.ChunkDelayMS > 0 {
					effDelay = time.Duration(out.ChunkDelayMS) * time.Millisecond
				}
				if !(effMode == openai.ModeOnce && out.ChunkDelayMS == 0) && effDelay > 0 && out.Answer.Text != "" && !(req.Endpoint == openai.EndpointResponses && out.Answer.Reasoning != "") {
					if rem := openai.MissingSuffix(emitted.String(), out.Answer.Text); rem != "" {
						if !streamChunks(r.Context(), sw, enc, rem, effMode, effDelay) {
							return
						}
					}
				}
				sw.write(enc.Finish(out.Envelope, out.Answer))
			case out.InjectErr != nil && out.InjectErr.DropMidStream:
				if !sw.started {
					sw.write(enc.Delta("..."))
				}
				panic(http.ErrAbortHandler)
			case !sw.started:
				if out.InjectErr != nil {
					writeInjectedHTTPError(w, out.InjectErr)
				} else {
					writeError(w, out.Err(s.queue.Timeout()))
				}
			default:
				sw.write(enc.Error(out.Err(s.queue.Timeout())))
			}
			return
		}
		select {
		case <-waiter.C():
		case <-r.Context().Done():
			if waiter.Ended() {
				continue // the outcome raced the disconnect; try to send it
			}
			_ = s.queue.Release(row.ID, store.StateCancelled)
			return
		}
	}
}

func streamChunks(ctx context.Context, sw *sseWriter, enc openai.Stream, text, mode string, delay time.Duration) bool {
	chunks := splitWordChunks(text)
	if mode == openai.ModeCharChunk {
		chunks = splitCharChunks(text)
	}
	for _, chunk := range chunks {
		if !sw.write(enc.Delta(chunk)) {
			return false
		}
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-ctx.Done():
				return false
			}
		}
	}
	return true
}

func splitCharChunks(s string) []string {
	var chunks []string
	for _, r := range s {
		chunks = append(chunks, string(r))
	}
	return chunks
}

func splitWordChunks(s string) []string {
	var chunks []string
	start := 0
	seenWord := false
	for i, r := range s {
		if unicode.IsSpace(r) {
			if seenWord {
				chunks = append(chunks, s[start:i])
				start = i
				seenWord = false
			}
		} else {
			seenWord = true
		}
	}
	if start < len(s) {
		chunks = append(chunks, s[start:])
	}
	return chunks
}
