# Architecture

## Request flow

```mermaid
sequenceDiagram
    participant C as Client (openai SDK)
    participant V as /v1 endpoint
    participant DB as SQLite
    participant Q as QueueService (in-process)
    participant UI as Operator UI

    C->>V: POST /v1/chat/completions
    V->>DB: insert request (pending)
    V->>Q: park(request_id)
    V-->>UI: hub event over /events
    UI->>Q: POST /api/requests/{id}/stream-word (word-chunk only)
    Q-->>V: delta
    V-->>C: SSE delta
    UI->>DB: POST /api/requests/{id}/answer: insert response, state answered or streamed
    UI->>Q: resolve(request_id)
    Q-->>V: result
    V-->>C: JSON envelope, or final SSE frames
```

## Layout

```
humangpt/
├── app.py            # app factory, lifespan, API-key middleware, signal hook
├── __main__.py       # `humangpt` CLI entry point (forces one worker)
├── config.py         # .env + env var settings (no pydantic-settings)
├── container.py      # AppState: settings, db, queue, models, hub
├── core.py           # pure logic: state machine, word chunking, envelope helpers
├── db.py             # SQLite layer (stdlib sqlite3, thin typed wrapper)
├── parking.py        # ParkingLot protocol + in-process impl, QueueService, timeout sweep
├── hub.py            # in-process pub/sub for the UI's live updates
├── tokens.py         # usage estimate
├── summary.py        # parsed summary stored per request for the operator
├── models.py         # Pydantic v2 request/response models (the API contract)
├── respond.py        # wraps a human answer in the right envelope for an endpoint
├── sse.py            # chat-completions and Responses SSE frame encoders
├── live_stream.py    # live word-chunk streaming
├── endpoint_utils.py # shared endpoint helpers (parse, park, release, serve)
├── catalog.py        # models.json merged with models edited in Settings
├── endpoints/        # one module per /v1 resource group
│   ├── models.py     #   GET /v1/models
│   ├── chat.py       #   POST /v1/chat/completions
│   └── responses.py  #   POST /v1/responses
├── api/routes.py     # /api/*: queue, detail, actions, templates, settings
├── routers.py        # /v1 router registry
└── web/
    ├── routes.py     # SPA shell + /events SSE
    └── static/dist/  # committed Vite build

ui/                   # React + Tailwind source for the operator UI
tests/                # pytest suite
```

## Data model

SQLite, at `DB_PATH`. Tables:

- `requests`: id, endpoint, model, the full raw JSON `body`, a parsed `summary`, `state`,
  `created_at`, `answered_at`, `answered_by`, `claimed_by` / `claimed_at`, `interrupted_at`,
  `stream_mode`, `timeout_at`.
- `responses`: linked to a request. The full response JSON, `finish_reason`, `is_tool_call`,
  `tool_name`, `tool_arguments`, `stream_mode`, `created_at`.
- `templates`: name, body, timestamps.
- `models_meta`: `model_id`, `description`, `pricing` (JSON string). Edited on the Settings page
  and merged with `models.json`. The file sets the model ids; this table adds description and
  pricing and can add new ids.
- `settings`: key/value store for the Settings page (default stream mode, chunk delay).

## Request states

```mermaid
stateDiagram-v2
    [*] --> pending
    pending --> answered: operator answers (non-streaming)
    pending --> streamed: operator answers (streaming)
    pending --> timed_out: deadline passed or manual timeout
    pending --> discarded: operator discards
    pending --> interrupted: server shut down or restarted
    answered --> pending: return to queue
    streamed --> pending: return to queue
    timed_out --> pending: return to queue
    discarded --> pending: return to queue
    interrupted --> pending: return to queue
```

The rules live in `core.TRANSITIONS`. The move out of `pending` is atomic in SQL, which is what
makes the second of two answers get `409`.

## Restarts

Parked HTTP requests live in this process, so:

- **Graceful shutdown (SIGINT / SIGTERM).** The `humangpt` entry point installs a signal hook
  that interrupts parked requests before uvicorn waits for open connections. Without it,
  uvicorn would wait forever on parked connections. Every pending request moves to
  `interrupted`, and its client gets `503` with code `server_interrupted`.
- **Crash or `kill -9`.** The row stays `pending` with no one waiting on it. On the next start,
  a sweep moves every `pending` row to `interrupted`.

## One worker only

The parked-request table is an in-process `asyncio` structure (`parking.py`, behind the
`ParkingLot` protocol). Several uvicorn workers would each have their own table and strand
clients. The entry point forces `workers=1` and refuses `WEB_CONCURRENCY > 1`. A database- or
pub/sub-backed `ParkingLot` is the way to add multi-worker support if it is ever needed.

## Adding a `/v1` endpoint

For example, `/v1/embeddings`:

1. Create `humangpt/endpoints/embeddings.py`:

   ```python
   from fastapi import APIRouter, Depends
   from starlette.requests import Request

   from ..container import AppState
   from ..deps import get_state

   router = APIRouter(tags=["embeddings"])


   @router.post("/embeddings")
   async def embeddings(request: Request, state: AppState = Depends(get_state)):
       # Parse the body, create a pending row (endpoint="/v1/embeddings"),
       # await park_and_wait(...), and serve the answer. Copy the pattern
       # from humangpt/endpoints/chat.py.
       ...
   ```

2. Register it in `humangpt/routers.py`:

   ```python
   from .endpoints import chat, embeddings, models, responses

   v1_router.include_router(embeddings.router)
   ```

3. Add an answer builder in `humangpt/respond.py` and a summary in `humangpt/summary.py`.

4. Add integration tests that park a call, answer it through `/api`, and check the response.
   Cover the error paths (timeout, discard) too. See [testing.md](testing.md).

The queue, parking, UI, timeout, restart, and history code does not depend on the endpoint, so
nothing else needs to change.

## Out of scope

- Model generation of any kind.
- Real authentication or authorization beyond the optional static API key.
- `/v1` endpoints other than the ones above, beyond the pattern for adding one.
