# Operator API

The Go server exposes the operator API under `/api`. The TUI and any other operator client use
these JSON and SSE routes to inspect requests, stream deltas, and submit answers.

## Authentication

If `OPERATOR_TOKEN` is set, every `/api/*` request must send:

```
Authorization: Bearer <token>
```

Missing or wrong tokens get `401` with code `invalid_operator_token`. When `OPERATOR_TOKEN` is
unset, `/api/*` is open. `GET /healthz` and `GET /` never require a token.

## Routes

### Health and discovery

| Method and path | Notes |
|---|---|
| `GET /healthz` | Returns `{"ok": true, "version": "..."}`. |
| `GET /` | Returns service metadata and a hint pointing operators to `/api` and `humangpt attach`. |
| `GET /api/meta` | Returns `version`, `api_base_url`, `pending` count, `models`, `settings`, `api_key_mode` (`any` or `fixed`), `request_timeout_s`, `operators` count, `auto_rules`, `rules_file`, `rules_paused`, and `record_dir`. |
| `GET /api/events` | SSE live-update stream for operator clients. |

### Requests

| Method and path | Notes |
|---|---|
| `GET /api/requests` | Lists requests. Default returns `pending` oldest first. Pass `state=done` for finished requests newest first, `status` for an exact finished state, `endpoint` to filter by route, `q` to search by id, model, or summary, `limit` (default `200`), and `offset` for paging. Pending items include `live_client` (`true` while an HTTP waiter is parked). |
| `DELETE /api/requests` | Deletes all finished (non-pending) requests and their stored responses. Returns `{"ok": true, "deleted": n}`. |
| `POST /api/requests/discard-all` | Discards all pending requests (`503` to waiting clients). Returns `{"ok": true, "discarded": n}`. |
| `GET /api/requests/{id}` | Returns `request` (including `live_client`), `summary`, `body`, `response`, `answer`, `emitted` (live text already streamed while pending), and `suggestion` (from a matching `suggest` rule, if any). |
| `POST /api/requests/{id}/claim` | Optional JSON `{"operator": "name"}` (defaults to `"anonymous"`). Marks who is answering the request. |
| `POST /api/requests/{id}/delta` | Sends `{"text": "..."}` to a parked streaming request immediately. Returns `409` if the request is not pending or not streaming. |
| `POST /api/requests/{id}/answer` | Submits the final answer and wakes the parked `/v1` client. |
| `POST /api/requests/{id}/error` | Injects an error status (for example `429` with `Retry-After`), or drops a stream mid-flight (`drop_mid_stream: true`), moving the request to `errored`. |
| `POST /api/requests/{id}/discard` | Moves a pending request to `discarded` and releases the client with `503` (or a mid-stream error frame). |
| `POST /api/requests/{id}/timeout` | Moves a pending request to `timed_out` and releases the client with `504` (or a mid-stream error frame). |
| `POST /api/requests/{id}/requeue` | Moves a finished request back to `pending` and deletes its saved response. |
| `POST /api/requests/{id}/export/rule` | Appends a saved request and answer as a YAML rule on the server (`{"path": "..."}`, defaults to `RULES_FILE`). Reloads rules when the target matches `RULES_FILE`. |
| `POST /api/requests/{id}/export/fixture` | Writes a saved request and answer as a replay fixture on the server (`{"dir": "..."}`, defaults to `RECORD_DIR` or `fixtures`). |

### Templates, settings, and models

| Method and path | Notes |
|---|---|
| `GET /api/templates` | Lists saved templates sorted by name (`{"templates": [...]}`). |
| `PUT /api/templates/{name}` | Creates or replaces a template with `{"body": "..."}`. |
| `DELETE /api/templates/{name}` | Deletes a template by name. |
| `GET /api/settings` | Returns `stream_mode`, `stream_chunk_delay_ms`, `char_grace_ms`, `api_key`, `request_timeout_s`, `theme`, `bell`, and `rules_paused`. |
| `PUT /api/settings` | Updates `stream_mode` (`word-chunk`, `char-chunk`, or `once`), `stream_chunk_delay_ms` (`0`–`10000`), `char_grace_ms` (`0`–`10000`), `api_key`, `request_timeout_s` (`0`–`86400`), `theme` (`dark`, `light`, `high-contrast`), `bell`, and `rules_paused`. |
| `POST /api/rules/reload` | Reloads `RULES_FILE` from disk and returns updated `rules` and `auto_rules` counts. |
| `GET /api/models` | Lists the merged model catalog (`{"models": [...]}`). |
| `PUT /api/models/{id...}` | Creates or updates model metadata and capability overrides (`description`, `pricing`, `vision`, `tool_use`, `max_model_len`). |
| `DELETE /api/models/{id...}` | Deletes a stored model entry. |

## Answer and delta shapes

`POST /api/requests/{id}/delta` takes one required field:

```json
{"text": "Hello "}
```

`POST /api/requests/{id}/answer` accepts:

```json
{
  "operator": "alice",
  "text": "Hello world",
  "reasoning": "Optional thinking summary",
  "refusal": "",
  "tool_calls": [
    {"id": "call_1", "name": "get_weather", "arguments": {"city": "Paris"}}
  ],
  "finish_reason": "stop",
  "chunk_delay_ms": 0,
  "stream_mode": "once"
}
```

- All fields are optional when defaults make sense. Empty `operator` becomes `"anonymous"`.
- If live deltas were already sent and `text` is empty, the already-emitted text is kept.
- Each tool call needs a non-empty `name`. `arguments` may be a JSON object or a JSON string;
  empty `arguments` becomes `"{}"` and invalid JSON returns `400`. Missing `id` gets a generated
  `call_...` id.
- `finish_reason` may be `stop`, `length`, `content_filter`, or `tool_calls`. When omitted, it
  defaults to `tool_calls` if `tool_calls` is non-empty, otherwise `stop`.
- Set `refusal` to emit a refusal message (usually with `finish_reason: "content_filter"`).
- Set `chunk_delay_ms` to pace streaming chunks per request (overriding the Settings default).
- Set `stream_mode` to override the stream mode for this final submit (`once` skips extra chunk
  splitting when `chunk_delay_ms` is `0`).
- Success returns `{"ok": true, "request_id": "...", "state": "answered"|"streamed", "response": {...}}`.

`POST /api/requests/{id}/error` accepts:

```json
{
  "status": 429,
  "type": "rate_limit_error",
  "code": "rate_limit_exceeded",
  "message": "Rate limit exceeded.",
  "retry_after_s": 5,
  "drop_mid_stream": false
}
```

## Live events (`/api/events`)

`/api/events` sends SSE frames with `event: <type>` and JSON `data:`:

- `hello`: sent on connect with `{"version": "..."}`.
- `request.created`: new pending request (`{"type", "id", "state"}`).
- `request.updated`: claim, answer, release, or requeue (`{"type", "id", "state"}`).
- `templates.updated`, `settings.updated`, `models.updated`: sent after catalog or settings edits.
- `: keepalive`: comment sent every `UI_SSE_KEEPALIVE_S` seconds when idle.

## Error codes

Errors use the OpenAI error envelope (`{"error": {"message", "type", "param", "code"}}`):

| Status | `code` | Meaning |
|---|---|---|
| `400` | `invalid_request` or `null` | Malformed JSON or invalid field values. |
| `401` | `invalid_operator_token` | `OPERATOR_TOKEN` is set and the Bearer token is missing or wrong. |
| `404` | `request_not_found`, `unknown_url` | Unknown request, template, model id, or `/api/*` route. |
| `409` | `request_not_pending` | Action requires a `pending` request. |
| `409` | `request_not_streaming` | `/delta` called on a non-streaming request. |
| `409` | `request_pending` | `/requeue` called on a request that is already `pending`. |
