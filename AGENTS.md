# AGENTS.md

Guidance for coding agents working on HumanGPT. Read this before changing code.

## Project

HumanGPT is an OpenAI-compatible mock API for QA and testing. No model writes the answers. Every
request to `/v1/*` is saved, parked in a queue, and answered by a human in a web UI. The answer
goes back to the caller in the same shape the OpenAI API uses.

People use it to test code that talks to OpenAI: SDK wiring, prompts, tool calls, streaming, and
vision input. Saved templates give repeatable answers for regression tests.

Three ideas explain the whole app:

1. **A request is parked, not answered.** The `/v1` handler writes a `pending` row to SQLite and
   then waits on an in-process `asyncio` future (`parking.py`). The HTTP connection stays open
   until a human answers, the request times out, or someone discards it.
2. **The operator UI wakes the waiter.** The React UI calls `/api/*`. An answer writes a
   `responses` row, moves the request out of `pending`, and resolves the parked future. In
   `word-chunk` mode each typed word is pushed to the waiting client as an SSE delta before the
   final answer.
3. **One process holds the queue.** Parked requests live in memory, so the app must run with
   exactly one uvicorn worker. A restart marks any leftover `pending` row as `interrupted`.

## Architecture

```
humangpt/
├── app.py            # app factory, lifespan, API-key middleware, signal hook
├── __main__.py       # `humangpt` CLI entry point (forces one worker)
├── config.py         # .env + env var settings
├── core.py           # pure logic: state machine, word chunking, envelope helpers
├── db.py             # SQLite layer (stdlib sqlite3)
├── parking.py        # ParkingLot protocol, in-process impl, QueueService, timeout sweep
├── endpoints/        # one module per /v1 resource: models, chat, responses
├── endpoint_utils.py # parse, park, release, serve helpers shared by endpoints
├── live_stream.py    # live word-chunk SSE streaming
├── sse.py            # SSE frame encoders for chat and Responses
├── respond.py        # wraps a human answer in the endpoint's envelope
├── models.py         # Pydantic request/response models (the API contract)
├── tokens.py         # usage estimate (UTF-8 bytes / 4)
├── summary.py        # parsed summary shown to the operator
├── catalog.py        # models.json merged with models edited in Settings
├── hub.py            # in-process pub/sub for the UI's /events stream
├── api/routes.py     # /api/* JSON API used by the UI
└── web/              # serves the built SPA and /events
ui/                   # React + Tailwind source, built into humangpt/web/static/dist
tests/                # pytest suite (unit + in-process integration)
```

Read [docs/architecture.md](docs/architecture.md) for the data model, the state machine, restart
rules, and how to add a new `/v1` endpoint.

## Commands

```sh
python -m venv .venv && source .venv/bin/activate
pip install -e ".[dev]"     # app + pytest, openai SDK, ruff

make run                    # python -m humangpt, serves http://127.0.0.1:8000
make lint                   # ruff check .
python -m pytest -q         # Python tests
make test-ui                # UI unit tests (node --test), needs Node 20+
make build-ui               # rebuild humangpt/web/static/dist from ui/
make go-test                # go vet + race tests for the Go v2 core
make go-build               # build static bin/humangpt (CGO_ENABLED=0)
make test-compat            # run openai-python SDK compat tests against Go
```

Do not run `make build` unless you mean to release. It uploads the package to PyPI with `twine`.
To check packaging without uploading, run `python -m build && python -m twine check dist/*`.

## Git workflow

`main` is the only long-lived branch and must always pass CI.

1. **Branch per feature.** Create the branch from an up-to-date `main` before the first edit.
   Use a prefix: `feat/`, `fix/`, `docs/`, `chore/`, `test/`, `refactor/`.
2. **Commit at milestones.** One commit per working stage, not per file and not one giant commit
   at the end. A stage is something you can describe in one sentence, such as "add the embeddings
   endpoint" or "stream tool calls on the Responses API".
3. **Push when a stage is done.** Do not sit on unpushed work across sessions.
4. **Open one pull request when the feature is complete.** Not per stage. The PR body says what
   changed, why, and how it was tested. Fill in `.github/PULL_REQUEST_TEMPLATE.md`.
5. **Squash merge, then delete the branch.** The squash commit message follows the same rules as
   a normal commit.

Commit messages use Conventional Commits, matching the existing history:

```
<type>(<scope>): <short summary>

<optional body: what changed and why>
```

Types in use: `feat`, `fix`, `docs`, `test`, `refactor`, `chore`, `perf`, `ci`. Scope is the area,
such as `api`, `ui`, `stream`, `db`, `docs`, `ci`.

Never force-push to `main`. Never commit to `main` directly.

### Releases

The version lives in two places: `pyproject.toml` and the `FastAPI(version=...)` call in
`humangpt/app.py`. Bump both together. List the changes since the last tag from the history, not
from memory:

```sh
git log --oneline "$(git describe --tags --abbrev=0)..main"
```

## Testing

Run lint and the full suite before opening a pull request:

```sh
make lint && python -m pytest -q && make test-ui && make go-test && make test-compat
```

CI (`.github/workflows/ci.yml`) runs the Python checks on Python 3.11, 3.12, and 3.13, runs the
UI unit tests, builds the Python package, and runs the Go vet/race/build/SDK compat job. It
fails when fewer tests ran than a floor. When you add tests, raise `MINIMUM_PYTHON_TESTS`,
`MINIMUM_UI_TESTS`, `MINIMUM_GO_TESTS`, or `MINIMUM_COMPAT_TESTS` in the workflow to the new
count.

- **Unit tests** cover pure modules with no app: `core`, `tokens`, `sse`, `summary`, `models`,
  `respond`, `config`, `db`, `parking`. Name them `tests/test_units_<module>.py`.
- **Integration tests** build the real app with `create_app` and drive it in-process through
  `httpx.ASGITransport` (see `tests/conftest.py`). A test parks a `/v1` call with `parked_post`,
  finds the row with `find_pending_row`, answers it with `answer_via_web`, then checks the
  client's response. This is the same event loop the single-worker server uses.
- **SDK tests** (`tests/test_sdk_integration.py`) point the real `openai` client at the app. Any
  change to a wire format must keep these passing.
- **UI unit tests** sit next to the code as `ui/src/*.test.js` and run with `node --test`. Keep
  logic that can be tested (word locking, request view shaping) in plain `.js` modules, not in
  JSX components.

Add a unit test for any new pure function, and an integration test for any new route or
streaming path. Every new streaming path needs a test for the error case too (timeout, discard,
interrupt), not only the happy path.

Read [docs/testing.md](docs/testing.md) for the layout, fixtures, and CI details.

## Writing

Write plain text. Use short sentences and common words.

- Say "use" not "utilize". Say "start" not "initialize". Say "check" not "ascertain".
- One idea per sentence. If a sentence has three commas, split it.
- Explain what the reader needs to know. Do not pad.

This applies to commit messages, PR bodies, code comments, log messages, and documentation.
Comments explain why, not what.

Keep `README.md` short: what it is, install, quick start, and links. Details live in `docs/`:

- [docs/api.md](docs/api.md) owns the `/v1` surface, envelopes, usage estimate, streaming, and
  errors.
- [docs/operator-ui.md](docs/operator-ui.md) owns the UI pages and the claim and answer rules.
- [docs/operator-api.md](docs/operator-api.md) owns the Go server's `/api/*` operator API.
- [docs/tui.md](docs/tui.md) owns the Go Bubble Tea TUI, keybindings, and `humangpt attach`.
- [docs/automation.md](docs/automation.md) owns YAML rules, record/replay fixtures, and error injection.
- [docs/architecture.md](docs/architecture.md) owns the layout, data model, restart behaviour,
  and the guide to adding an endpoint.
- [docs/configuration.md](docs/configuration.md) owns env vars and the security note.
- [docs/install.md](docs/install.md) owns binary installation, `install.sh`, and Docker setup.
- [docs/testing.md](docs/testing.md) owns the test layout and CI.

Update the doc that owns a behaviour in the same pull request as the change.

## Boundaries

**Always**

- Run lint and all tests before opening a pull request.
- Add a test when you add a function or route that can be tested.
- Keep wire formats compatible with the official `openai` Python SDK.
- Rebuild `humangpt/web/static/dist` with `make build-ui` when you change `ui/src`, and commit
  the build. The app serves the committed bundle, so users need no Node.
- Keep one uvicorn worker. Anything that needs shared state across workers must go behind the
  `ParkingLot` protocol.
- Update this file when you learn something a future agent needs.

**Never**

- Add real model generation anywhere in the loop. That defeats the point of the tool.
- Fetch user-supplied image URLs on the server. The browser loads them, so there is no SSRF path.
- Commit `.env`, SQLite files (`data/`, `*.db`), or `ui/node_modules`.
- Run `make build` or `twine upload` without being asked.
- Commit to `main` directly or force-push.

## Small changes

Make the smallest change that reaches the goal. Do not add abstractions or infrastructure for
problems the project does not have yet.

## References

- [OpenAI API reference](https://platform.openai.com/docs/api-reference) — the shapes HumanGPT
  copies.
- [openai-python](https://github.com/openai/openai-python) — the SDK the integration tests use.
  `src/openai/_streaming.py` shows how it reads SSE and errors.
- [FastAPI](https://fastapi.tiangolo.com/) and [Starlette](https://www.starlette.io/) — app and
  streaming responses.
- [AGENTS.md format](https://agents.md/)

When you find a source that explains something this file does not, add it here with one line
saying what it covers.
