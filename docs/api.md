# API reference

HumanGPT serves an OpenAI-compatible API under `/v1`. Every call is parked until a human
answers it in the operator UI, then returned in the OpenAI shape.

## Routes

| Route | Fields read |
|---|---|
| `GET /v1/models` | Model list from `MODELS_CONFIG`, merged with models added or overridden in Settings. OpenAI `list` envelope with vision, tool-use, and context metadata (`architecture.input_modalities`, `input_modalities`, `capabilities.vision`, `capabilities.tool_use`, `supports_vision`, `max_model_len`, `context_length`). |
| `POST /v1/chat/completions` | `model`, `messages` (system, user, assistant, tool, developer), `max_tokens`, `temperature`, `top_p`, `seed`, `stop`, `presence_penalty`, `frequency_penalty`, `logprobs` / `top_logprobs` (echoed, not computed), `response_format`, `metadata`, `user`, `tools`, `tool_choice`, `parallel_tool_calls`, `stream`, `stream_options.include_usage`, `n`. Vision `content` parts (`text`, `image_url`, `image`), both http(s) and `data:` URIs. |
| `POST /v1/responses` | `model`, `input` (a string, or an item array with `message`, `input_image`, `image`, and `function_call_output` items including image parts), `instructions`, `tools` (flat or nested function tools), `tool_choice`, `parallel_tool_calls`, `max_output_tokens`, `temperature`, `top_p`, `seed`, `stream`, `metadata`, `store`, `previous_response_id` (expands prior thread up to depth 50), `include`. |
| `GET /v1/responses/{id}` | Returns a stored Responses API envelope by `resp_...` id, or `404 response_not_found`. |
| `DELETE /v1/responses/{id}` | Deletes a stored response by `resp_...` id and returns `{"id", "object": "response.deleted", "deleted": true}`, or `404 response_not_found`. |
| `POST /v1/completions` | Legacy completions: `model`, `prompt` (string or string list), `max_tokens`, `temperature`, `top_p`, `stop`, `stream`, `stream_options.include_usage`, `n`. Parked and answered like chat requests. |
| `POST /v1/embeddings` | Deterministic unit-normalized vectors: `model`, `input` (string or string list), `encoding_format` (`float` or `base64`), `dimensions`. Answers at once without parking. |

POST routes also accept a non-OpenAI `stream_mode` field (`word-chunk`, `char-chunk`, or `once`)
that overrides the Settings default for that one request. Send it from the SDK with
`extra_body={"stream_mode": "once"}`.

Unknown JSON fields are accepted, like the real API. Bodies that are not valid get an
OpenAI-style error.

## Errors

```json
{"error": {"message": "…", "type": "invalid_request_error", "param": null, "code": "invalid_request"}}
```

| Status | When | `code` |
|---|---|---|
| `400` | Body is not JSON, or a required field is missing or wrong | `invalid_request` or `null` |
| `401` | `OPENAI_API_KEY` is set and the request sent a different key | `invalid_api_key` |
| `404` | Unknown `previous_response_id`, or `GET`/`DELETE /v1/responses/{id}` miss | `response_not_found` |
| `409` | The operator answered a request that is no longer pending (operator API) | `request_not_pending` |
| `503` | No rule matched with `unmatched: error` | `no_matching_rule` |
| `503` | The operator discarded the request | `request_discarded` |
| `503` | The server shut down before anyone answered | `server_interrupted` |
| `504` | The request waited longer than `MOCK_REQUEST_TIMEOUT_S` | `request_timeout` |

The operator API under `/api` is for the UI, not for SDK clients. It returns `404` with
`{"error": "no such request"}` for an unknown request id.

The openai SDK retries `5xx` responses by default (`max_retries=2`). A retried call shows up as
a new request in the queue. Set `max_retries=0` on the client when that gets in the way.

## Non-streaming responses

Chat completions return `id`, `object="chat.completion"`, `created`, `model`,
`system_fingerprint`, `usage`, and `choices[0]`. The choice has `message.role="assistant"` and a
`finish_reason` of `stop`, or `tool_calls` when the operator answered with a tool call. When
optional reasoning text is supplied, `message.reasoning_content` is included.

The Responses API returns a `response` object. Its `output` starts with a `reasoning` item (when
reasoning text is supplied), followed by a `message` item with `output_text` content, and any
`function_call` items. It echoes `previous_response_id` and `parallel_tool_calls`.

## Usage numbers

OpenAI's tokenizer is not public, so `usage` is an estimate:

- **Prompt tokens:** UTF-8 bytes of each message divided by 4 (at least 1). Tool definitions
  count by their compact JSON. A base64 `data:` image counts as 765 tokens and an http(s) image
  URL as 85. Prior turns loaded via `previous_response_id` add to prompt tokens.
- **Reasoning tokens:** the same bytes / 4 rule on optional reasoning text, reported under
  `completion_tokens_details.reasoning_tokens` (Chat) or `output_tokens_details.reasoning_tokens`
  (Responses).
- **Completion tokens:** answer text, tool calls, and reasoning tokens combined.
- **Total:** prompt + completion.

The same request and answer always give the same numbers, so tests can assert on them.

## Streaming

`stream: true` requests are still parked and answered by a human. The response headers are sent
when the first frame is ready, not when the request arrives.

There are three delivery modes. The default is set in the **Settings** tab, and a request can
override it with `stream_mode`.

- **`word-chunk`** (default): each word the operator finishes (a word followed by a space or a
  newline) is sent to the client at once and then locked in the reply box. `Ctrl+S` or `Alt+Enter`
  sends the end of the stream. `MOCK_STREAM_CHUNK_DELAY_MS` slows the pace.
  - Each separator is sent once. Typing `1 2 3 4 5` streams the deltas
    `["1", " 2", " 3", " 4", " 5"]`. A trailing separator is trimmed when the operator finishes.
    The lock logic lives in `internal/tui/wordlock.go`.
  - If the client got only part of the answer as live deltas, the rest is sent before the final
    frames. The text the client builds up always equals the final answer.
- **`char-chunk`**: holds newly typed characters for `MOCK_CHAR_GRACE_MS` (default `250` ms) before
  sending them as single-character SSE deltas so typos can be erased before reaching the client.
- **`once`**: the operator types freely and presses `Ctrl+S` or `Alt+Enter`. The whole answer
  goes out as one delta.

### Chat completions frames

`data: {json}\n\n` framing. When reasoning text is supplied, a `delta.reasoning_content` chunk is
sent before content deltas. Text answers send `delta.content` chunks, then:

1. a chunk with `finish_reason`
2. a usage chunk, when `stream_options.include_usage` is set
3. `data: [DONE]`

A tool-call answer sends the `delta.tool_calls` sequence (id and name first, then argument
pieces), then `finish_reason="tool_calls"` and `[DONE]`.

### Responses API events

`event: <type>\ndata: {json}\n\n` framing. A text answer sends:

```
response.created → response.in_progress → response.output_item.added →
response.content_part.added → response.output_text.delta (per word) →
response.output_text.done → response.content_part.done →
response.output_item.done → response.completed
```

When reasoning text is supplied, a `reasoning` item is streamed before the message item using
`response.output_item.added`, `response.reasoning_summary_part.added`,
`response.reasoning_summary_text.delta`, `response.reasoning_summary_text.done`,
`response.reasoning_summary_part.done`, and `response.output_item.done`.

A tool-call answer sends:

```
response.created → response.in_progress → response.output_item.added (function_call) →
response.function_call_arguments.delta → response.function_call_arguments.done →
response.output_item.done → response.completed
```

If the operator streamed words before marking the answer as a tool call, those words are closed
out as a message item at `output_index` 0 and the function call follows at `output_index` 1.

### When a stream ends without an answer

- **Before any frame was sent** (the operator discarded it, it timed out, or the server shut
  down): the client gets the same `503` / `504` JSON error as a non-streaming call.
- **After frames were sent:** the status is already `200`, so the error is the last frame.
  Chat sends `data: {"error": {...}}` with no `[DONE]`; the openai SDK raises `APIError`.
  The Responses API sends `event: error` with `{"type": "error", "code", "message", "param"}`
  and no `response.completed`.

The official `openai` Python SDK reads all of these without errors. Operators and rules can also
inject custom HTTP statuses (`429` with `Retry-After`, `500`, `400`, `401`), `content_filter`
refusals, `length` finishes, slow streams, or mid-stream drops. See
[docs/automation.md](automation.md) and `compat/test_sdk_compat.py`.
