# Architecture

## Request flow

```mermaid
sequenceDiagram
    participant C as Client (openai SDK)
    participant V as /v1 handler (internal/server)
    participant DB as SQLite (internal/store)
    participant Q as Queue (internal/queue)
    participant T as TUI (internal/tui)

    C->>V: POST /v1/chat/completions
    V->>DB: insert request (pending)
    V->>Q: park(request_id)
    V-->>T: event over /api/events (SSE)
    T->>Q: POST /api/requests/{id}/delta (word-chunk only)
    Q-->>V: delta
    V-->>C: SSE delta
    T->>DB: POST /api/requests/{id}/answer: insert response, mark answered or streamed
    T->>Q: resolve(request_id)
    Q-->>V: result
    V-->>C: JSON envelope, or final SSE frames
```

Automated requests short-circuit before `park`: `POST /v1/embeddings` computes deterministic vectors at once, `--replay` matches a saved JSON fixture, and `--rules` applies matching `auto` rules right away.

## Layout

```
cmd/humangpt/        # CLI entry point (tui, serve, attach, queue, reply, db prune, rules check, version)
internal/
├── config/          # .env + env var + CLI flag config
├── store/           # SQLite storage via modernc.org/sqlite (CGO-free)
├── openai/          # request parsing, usage tokens, envelopes, SSE frames, embeddings
├── schema/          # JSON Schema example generation and argument validation
├── queue/           # in-process parked waiters, SSE event hub, timeout sweep
├── rules/           # YAML rules engine (auto / suggest, template variables)
├── replay/          # session fixture recorder and deterministic player
├── server/          # HTTP server: /v1/* endpoints and /api/* operator API
├── client/          # Go HTTP + SSE client used by the TUI
└── tui/             # Bubble Tea + Lip Gloss operator interface
compat/              # official openai Python SDK compatibility test suite
examples/            # SDK quickstart and starter YAML rules
scripts/             # install.sh verification script
```

## Data model

SQLite database at `DB_PATH` (defaulting to the user's XDG / Application Support / AppData folder):

- `requests`: id, endpoint, model, raw JSON `body`, parsed `summary`, `state`, `created_at`,
  `updated_at`, `answered_at`, `answered_by`, `claimed_by` / `claimed_at`, `stream`, `stream_mode`.
- `responses`: linked to a request. Full response JSON, serialized operator answer,
  `finish_reason`, `created_at`.
- `templates`: name, body, timestamps.
- `models`: `id`, `description`, `pricing`, `vision`, `tool_use`, `max_model_len`. Merged with
  `MODELS_CONFIG` and edited in Settings.
- `settings`: key/value store for default stream mode (`word-chunk`, `char-chunk`, or `once`),
  chunk delay, char grace delay, timeout, theme, bell, API key, and rules pause state.

## Request states

```mermaid
stateDiagram-v2
    [*] --> pending
    pending --> answered: operator or rule answers (non-streaming)
    pending --> streamed: operator or rule answers (streaming)
    pending --> errored: operator or rule injects error / drop
    pending --> timed_out: deadline passed or operator timeout
    pending --> discarded: operator discards
    pending --> interrupted: server shut down or restarted
    answered --> pending: requeue
    streamed --> pending: requeue
    errored --> pending: requeue
    timed_out --> pending: requeue
    discarded --> pending: requeue
    interrupted --> pending: requeue
```

Transitions out of `pending` happen under an atomic SQLite update in `internal/store`, so racing operator answers get `409 request_not_pending`.

## Restarts and shutdown

Parked HTTP handlers block on channels inside one Go server process:

- **Graceful shutdown (`SIGINT` / `SIGTERM`):** `internal/queue` interrupts all waiting channels before HTTP shutdown drains. Every pending row moves to `interrupted` and callers receive `503 server_interrupted`.
- **Crash or `SIGKILL`:** Leftover `pending` rows have no live waiters. On startup, the server sweeps leftover `pending` rows to `interrupted`.

## Adding a `/v1` endpoint

1. Add request parsing, response envelope builder, and SSE encoder in `internal/openai/`.
2. Register the route in `internal/server/server.go` and connect it to `handleV1` in `internal/server/v1.go`.
3. Update `buildEnvelope` in `internal/server/server.go` so answers wrap cleanly.
4. Add server unit tests in `internal/server/` and an official SDK test in `compat/test_sdk_compat.py`.

## Out of scope

- Model generation of any kind.
- Multi-user authentication beyond optional static `OPENAI_API_KEY` and `OPERATOR_TOKEN`.
