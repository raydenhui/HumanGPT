# Testing

## Running the tests

```sh
pip install -e ".[dev]"
make lint                  # ruff check .
python -m pytest -q        # all Python tests
python -m pytest -q tests/test_streaming_errors.py   # one file
make test-ui               # UI unit tests (node --test), Node 20+
make go-test               # Go vet + race tests (Go 1.24+)
make test-compat           # openai-python SDK tests against the Go binary
```

`make test` runs the Python tests and then the UI tests.

## Layout

| Kind | Files | What they cover |
|---|---|---|
| Unit | `tests/test_units_*.py`, `tests/test_core_unit.py`, `tests/test_live_stream_unit.py` | Pure modules with no app: state machine, tokens, SSE framing, summaries, models, envelopes, config, SQLite layer, parking lot, hub. |
| CLI | `tests/test_cli.py` | The `humangpt` entry point: settings from `.env`, flag overrides, the one-worker rule. `uvicorn.run` is replaced, so no server starts. |
| Integration | `tests/test_chat_completions.py`, `tests/test_responses_api.py`, `tests/test_models_endpoint.py`, `tests/test_vision.py`, `tests/test_settings.py`, `tests/test_timeout.py`, `tests/test_web_ui.py`, `tests/test_web_routes.py`, `tests/test_api_key.py`, `tests/test_app_lifecycle.py` | The real app driven in-process: parking and answering, streaming, vision, settings, timeouts, operator API, SPA routes and `/events`, the API key guard, shutdown and the signal hook. |
| Streaming edges | `tests/test_streaming_errors.py`, `tests/test_responses_tool_stream.py` | Streams that end without an answer, and tool-call answers on streams. |
| SDK | `tests/test_sdk_integration.py` | The official `openai` client pointed at the app. Proves wire compatibility. |
| Go unit & server | `cmd/humangpt/*_test.go`, `internal/*/*_test.go` | Go config, OpenAI wire formats, JSON Schema generator/validator (`internal/schema`), YAML rules (`internal/rules`), fixture record/replay (`internal/replay`), SQLite store, queue, HTTP server, operator client (`internal/client`), Bubble Tea TUI (`internal/tui`), and CLI. |
| SDK compat (Go) | `compat/test_sdk_compat.py` | Runs the official `openai` Python SDK over real HTTP against `humangpt serve`, including rules, record/replay, and error injection. |
| UI | `ui/src/*.test.js` | Word locking and request view shaping, with `node:test`. |

## Fixtures

`tests/conftest.py` builds the app with `create_app` on a temporary SQLite file and a temporary
`models.json`, runs its lifespan, and serves it through `httpx.ASGITransport`. Tests and the app
share one event loop, which is how the single-worker server runs.

| Fixture or helper | Use |
|---|---|
| `settings` | A `Settings` on temp paths. Change a field with `dataclasses.replace(settings, ...)`. |
| `app`, `client`, `state` | The running app, an `httpx.AsyncClient` for it, and its `AppState`. |
| `parked_post(client, path, body)` | Start a `/v1` call as a task without waiting for the answer. |
| `find_pending_row(state, endpoint=...)` | Wait for the parked request's row and return it. |
| `answer_via_web(client, id, ...)` | Answer through `/api/requests/{id}/answer`, like the UI. |
| `push_word(client, id, word)` | Send one live word-chunk delta, like the UI while typing. |
| `chat_frames(text)`, `responses_events(text)` | Parse an SSE body. |

A typical integration test:

```python
async def test_answer_round_trip(client, state):
    task = await parked_post(client, "/v1/chat/completions", BODY)
    row = await find_pending_row(state)
    await answer_via_web(client, row.id, text="Hello")
    resp = await task
    assert resp.json()["choices"][0]["message"]["content"] == "Hello"
```

`ASGITransport` buffers a streaming body until it ends, so streaming tests read the whole SSE
body after the answer and then parse it.

For a test that needs to see the database after shutdown, build the app yourself and drive
`app.router.lifespan_context(app)` (see `tests/test_app_lifecycle.py`).

## What to add

- A unit test for each new pure function.
- An integration test for each new route or streaming path, including its error cases
  (timeout, discard, shutdown), not only the answer.
- An SDK test when a wire format changes.
- A `*.test.js` file next to any new plain JS module in `ui/src`.

## CI

`.github/workflows/ci.yml` runs on every pull request and every push to `main`:

- **python:** `ruff check` and `pytest` on Python 3.11, 3.12, and 3.13.
- **ui:** `node --test` on the UI modules.
- **package:** builds the sdist and wheel, runs `twine check`, installs the wheel in a clean
  environment, and fetches the UI shell and `/v1/models` from it.
- **go:** checks `gofmt`, runs `go vet` and `go test -race`, builds a static `CGO_ENABLED=0`
  binary, and runs `pytest compat` against it.

All four test jobs fail when fewer tests ran than their floor (`MINIMUM_PYTHON_TESTS`,
`MINIMUM_UI_TESTS`, `MINIMUM_GO_TESTS`, `MINIMUM_COMPAT_TESTS`). A pull request that deletes or
skips tests cannot pass on a smaller suite. Raise the floor in the same pull request when you
add tests.
