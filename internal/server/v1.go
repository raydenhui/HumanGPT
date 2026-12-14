package server

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/raydenhui/HumanGPT/internal/openai"
	"github.com/raydenhui/HumanGPT/internal/queue"
	"github.com/raydenhui/HumanGPT/internal/store"
)

const maxBodyBytes = 64 << 20 // base64 images can be large

func (s *Server) handleV1(parse func([]byte) (*openai.Request, *openai.APIError)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				writeError(w, openai.NewError(http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large",
					"The request body is larger than %d bytes", maxBodyBytes))
				return
			}
			writeError(w, openai.BadJSON())
			return
		}
		req, apiErr := parse(raw)
		if apiErr != nil {
			writeError(w, apiErr)
			return
		}

		mode := req.StreamMode
		if mode == "" {
			mode = s.settings().StreamMode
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

// serveJSON waits for the outcome and sends the envelope or the error.
func (s *Server) serveJSON(w http.ResponseWriter, r *http.Request, id string, waiter *queue.Waiter) {
	for {
		if _, out := waiter.Drain(); out != nil {
			if out.Answered() {
				writeRawJSON(w, http.StatusOK, out.Body)
			} else {
				writeError(w, out.Err(s.queue.Timeout()))
			}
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

// serveStream sends live deltas and then the final frames. The status line
// goes out with the first frame, so a request that ends without an answer
// before any frame gets the same JSON error as a non-streaming call. After
// that, an error is sent as the last SSE frame.
func (s *Server) serveStream(w http.ResponseWriter, r *http.Request, req *openai.Request, row *store.Request, waiter *queue.Waiter) {
	meta := openai.Meta{
		RequestID: row.ID, Model: row.Model, PromptTokens: req.Summary.PromptTokens,
		Created: int64(row.CreatedAt), ToolChoice: req.Summary.ToolChoice,
	}
	enc := openai.NewStream(req.Endpoint, meta, req.IncludeUsage)
	delay := time.Duration(s.settings().ChunkDelayMS) * time.Millisecond
	flusher, _ := w.(http.Flusher)
	started := false
	write := func(frames []string) bool {
		if len(frames) == 0 {
			return true
		}
		if !started {
			h := w.Header()
			h.Set("Content-Type", "text/event-stream")
			h.Set("Cache-Control", "no-cache")
			h.Set("Connection", "keep-alive")
			h.Set("X-Accel-Buffering", "no")
			w.WriteHeader(http.StatusOK)
			started = true
		}
		for _, f := range frames {
			if _, err := io.WriteString(w, f); err != nil {
				return false
			}
		}
		if flusher != nil {
			flusher.Flush()
		}
		return true
	}

	for {
		deltas, out := waiter.Drain()
		for _, d := range deltas {
			if !write(enc.Delta(d)) {
				_ = s.queue.Release(row.ID, store.StateCancelled)
				return
			}
			if delay > 0 {
				time.Sleep(delay)
			}
		}
		if out != nil {
			switch {
			case out.Answered():
				write(enc.Finish(out.Envelope, out.Answer))
			case !started:
				writeError(w, out.Err(s.queue.Timeout()))
			default:
				write(enc.Error(out.Err(s.queue.Timeout())))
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
