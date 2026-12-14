# AGENTS.md

Guidance for coding agents working on HumanGPT. Read this before changing code.

## Project

HumanGPT is an OpenAI-compatible mock API for QA and testing. No model writes the answers. Every
request to `/v1/*` is saved, parked in a queue, and answered by a human in the terminal UI (or matched
by YAML rules or recorded fixtures). The answer goes back to the caller in the exact OpenAI shape.

People use it to test code that talks to OpenAI: SDK wiring, prompts, tool calls, streaming,
structured outputs, embeddings, vision input, and error handling.

Three ideas explain the app:

1. **A request is parked, not answered.** The `/v1` handler writes a `pending` row to SQLite and
   waits on an in-process waiter channel (`internal/queue`). The HTTP connection stays open until a
   human answers, an error is injected, the request times out, or someone discards it.
2. **The operator UI wakes the waiter.** The Bubble Tea TUI calls `/api/*` via `internal/client`. An
   answer writes a `responses` row, moves the request out of `pending`, and wakes the parked waiter.
   In `word-chunk` mode each finished word streams to the client as an SSE delta as you type.
3. **One server process holds the queue.** Parked waiters live in memory, so `humangpt serve` runs in
   one process. Multiple operators can still work together with `humangpt attach`. On startup, any
   leftover `pending` row moves to `interrupted`.

## Architecture

```
cmd/humangpt/        # CLI entry point (tui, serve, attach, rules check, version)
internal/
├── config/          # .env + env var + CLI flag config
├── store/           # SQLite storage via modernc.org/sqlite (CGO-free)
├── openai/          # request parsing, usage tokens, envelopes, SSE frames, embeddings
├── schema/          # JSON Schema example generation and argument validation
├── queue/           # parked waiters, SSE event hub, timeout sweep
├── rules/           # YAML rules engine (auto / suggest, template variables)
├── replay/          # JSON fixture recorder and deterministic player
├── server/          # HTTP server: /v1/* endpoints and /api/* operator API
├── client/          # Go HTTP + SSE client used by the TUI
└── tui/             # Bubble Tea + Lip Gloss operator TUI and modals
compat/              # official openai Python SDK compatibility suite
examples/            # SDK quickstart and example YAML rules
scripts/             # install.sh verification script
```

Read [docs/architecture.md](docs/architecture.md) for the data model, the state machine, restart
rules, and how to add a new `/v1` endpoint.

## Commands

```sh
make build                  # build static bin/humangpt (CGO_ENABLED=0)
make run                    # go run ./cmd/humangpt
make serve                  # go run ./cmd/humangpt serve
make lint                   # gofmt check + go vet ./...
make test                   # go vet ./... && go test -race -count=1 ./...
make test-compat            # run openai-python SDK compat suite against Go
make test-install           # test install.sh and SHA-256 verification
```

## Git workflow

`main` is the only long-lived branch and must always pass CI.

1. **Branch per feature.** Create the branch from an up-to-date `main` before the first edit. Use a
   prefix: `feat/`, `fix/`, `docs/`, `chore/`, `test/`, `refactor/`.
2. **Commit at milestones.** One commit per working stage, not per file and not one giant commit at
   the end. A stage is one clear change, such as "add the embeddings endpoint".
3. **Push when a stage is done.** Do not sit on unpushed work across sessions.
4. **Open one pull request when the feature is complete.** Not per stage. The PR body says what
   changed, why, and how it was tested. Fill in `.github/PULL_REQUEST_TEMPLATE.md`.
5. **Squash merge, then delete the branch.** The squash commit message follows the same rules as a
   normal commit.

Commit messages use Conventional Commits:

```
<type>(<scope>): <short summary>

<optional body: what changed and why>
```

Types in use: `feat`, `fix`, `docs`, `test`, `refactor`, `chore`, `perf`, `ci`. Scope is the area,
such as `api`, `tui`, `server`, `rules`, `install`, `docker`, `docs`, `ci`.

Never force-push to `main`. Never commit to `main` directly.

### Releases

Annotated tags matching `v*` trigger [`.github/workflows/release.yml`](.github/workflows/release.yml),
which runs GoReleaser and pushes multi-arch Docker images to `ghcr.io/raydenhui/humangpt`. Check
commits since the last tag from git history:

```sh
git log --oneline "$(git describe --tags --abbrev=0)..main"
```

## Testing

Run lint and all suites before opening a pull request:

```sh
make lint && make test && make build && HUMANGPT_BIN="$PWD/bin/humangpt" make test-compat && make test-install
```

CI ([`.github/workflows/ci.yml`](.github/workflows/ci.yml)) runs `go` (`gofmt`, `go vet`,
`go test -race`, static binary build, `rules check`, `ruff check`, and `pytest compat`) and
`distribution` (`install.sh`, `docker compose config`, Docker build + smoke test). It fails when
fewer tests ran than a floor. When you add tests, raise `MINIMUM_GO_TESTS` or `MINIMUM_COMPAT_TESTS`
in `.github/workflows/ci.yml` to the new count.

- **Go unit and server tests** (`cmd/humangpt/*_test.go`, `internal/*/*_test.go`): test pure
  packages, HTTP routes, SSE frames, TUI interactions, and CLI flags with `-race`.
- **SDK compat tests** (`compat/test_sdk_compat.py`): point the real `openai` Python SDK at
  `humangpt serve`. Any wire-format change must keep these passing.
- **Installer tests** (`scripts/test_install.sh`): verify `install.sh` against valid and tampered
  SHA-256 checksums.

Read [docs/testing.md](docs/testing.md) for details.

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
- [docs/operator-api.md](docs/operator-api.md) owns the `/api/*` operator API.
- [docs/tui.md](docs/tui.md) owns the Bubble Tea TUI, keybindings, and `humangpt attach`.
- [docs/automation.md](docs/automation.md) owns YAML rules, record/replay fixtures, and error
  injection.
- [docs/architecture.md](docs/architecture.md) owns the layout, data model, restart behaviour, and
  the guide to adding an endpoint.
- [docs/configuration.md](docs/configuration.md) owns env vars, CLI flags, and the security note.
- [docs/install.md](docs/install.md) owns binary installation, `install.sh`, and Docker setup.
- [docs/testing.md](docs/testing.md) owns the test layout and CI.

Update the doc that owns a behaviour in the same pull request as the change.

## Boundaries

**Always**

- Run `make lint`, `make test`, `make test-compat`, and `make test-install` before opening a PR.
- Add tests when you add a function, route, or TUI interaction.
- Keep wire formats compatible with the official `openai` Python SDK.
- Keep one server process holding the in-memory queue (`internal/queue`).
- Update this file when you learn something a future agent needs.

**Never**

- Add real model generation anywhere in the loop. That defeats the point of the tool.
- Fetch user-supplied image URLs on the server.
- Commit `.env` or SQLite files (`data/`, `*.db`).
- Commit to `main` directly or force-push.

## References

- [OpenAI API reference](https://platform.openai.com/docs/api-reference) — the shapes HumanGPT
  copies.
- [openai-python](https://github.com/openai/openai-python) — the SDK the compat tests use.
- [Bubble Tea](https://github.com/charmbracelet/bubbletea) & [Lip Gloss](https://github.com/charmbracelet/lipgloss) — terminal UI framework.
- [AGENTS.md format](https://agents.md/)
