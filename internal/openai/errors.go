// Package openai holds the OpenAI wire format: request parsing, usage
// estimates, response envelopes, and SSE frames. It has no I/O, so every
// function here can be tested without a server.
package openai

import (
	"encoding/json"
	"fmt"
)

// APIError is an error in the OpenAI shape, sent with an HTTP status.
type APIError struct {
	Status  int     `json:"-"`
	Message string  `json:"message"`
	Type    string  `json:"type"`
	Param   *string `json:"param"`
	Code    *string `json:"code"`
}

func (e *APIError) Error() string { return e.Message }

// CodeString is the error code, or "" when there is none.
func (e *APIError) CodeString() string {
	if e.Code == nil {
		return ""
	}
	return *e.Code
}

// Payload is the JSON body: {"error": {...}}.
func (e *APIError) Payload() map[string]any {
	return map[string]any{"error": e}
}

// JSON is the encoded payload.
func (e *APIError) JSON() []byte {
	b, _ := json.Marshal(e.Payload())
	return b
}

func strp(s string) *string { return &s }

// NewError builds an APIError. An empty code becomes null.
func NewError(status int, typ, code, format string, args ...any) *APIError {
	e := &APIError{Status: status, Type: typ, Message: fmt.Sprintf(format, args...)}
	if code != "" {
		e.Code = strp(code)
	}
	return e
}

// InvalidRequest is a 400 for a body that is structurally wrong.
func InvalidRequest(format string, args ...any) *APIError {
	return NewError(400, "invalid_request_error", "invalid_request", "Invalid request: "+format, args...)
}

// BadJSON is a 400 for a body that is not JSON at all.
func BadJSON() *APIError {
	return NewError(400, "invalid_request_error", "", "The request body is not valid JSON")
}

// InvalidAPIKey is a 401 for a wrong or missing key.
func InvalidAPIKey() *APIError {
	return NewError(401, "invalid_request_error", "invalid_api_key", "Incorrect API key provided")
}

// ModelNotFound is a 404 for GET /v1/models/{id}.
func ModelNotFound(id string) *APIError {
	e := NewError(404, "invalid_request_error", "model_not_found", "The model '%s' does not exist", id)
	e.Param = strp("model")
	return e
}

// ResponseNotFound is a 404 for missing or deleted /v1/responses/{id}.
func ResponseNotFound(id string) *APIError {
	return NewError(404, "invalid_request_error", "response_not_found", "Response with id '%s' not found.", id)
}

// Discarded is a 503 for a request the operator threw away.
func Discarded() *APIError {
	return NewError(503, "api_connection_error", "request_discarded", "Request discarded by the operator")
}

// Interrupted is a 503 for a request released because the server stopped.
func Interrupted() *APIError {
	return NewError(503, "api_connection_error", "server_interrupted",
		"Request interrupted: the HumanGPT server is shutting down before the operator could answer")
}

// Timeout is a 504 for a request that waited too long.
func Timeout(seconds int) *APIError {
	return NewError(504, "server_error", "request_timeout",
		"Request timed out after %ds waiting in the human queue", seconds)
}

// InjectError describes an operator- or rule-injected failure.
type InjectError struct {
	Status        int    `json:"status"`
	Type          string `json:"type"`
	Code          string `json:"code"`
	Message       string `json:"message"`
	RetryAfterS   int    `json:"retry_after_s,omitempty"`
	DropMidStream bool   `json:"drop_mid_stream,omitempty"`
}

// ToAPIError converts InjectError to an OpenAI APIError, applying sensible
// defaults for omitted fields.
func (e *InjectError) ToAPIError() *APIError {
	status := e.Status
	if status <= 0 {
		status = 500
	}
	typ := e.Type
	if typ == "" {
		switch {
		case status == 401:
			typ = "invalid_request_error"
		case status == 400 || status == 404:
			typ = "invalid_request_error"
		case status == 429:
			typ = "rate_limit_error"
		default:
			typ = "server_error"
		}
	}
	msg := e.Message
	if msg == "" {
		msg = "Injected error"
	}
	return NewError(status, typ, e.Code, "%s", msg)
}
