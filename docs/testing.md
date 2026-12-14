# Testing

## Running the tests

```sh
make lint           # gofmt check + go vet ./...
make test           # go vet ./... && go test -race -count=1 ./...
make build          # build static bin/humangpt
make test-compat    # run openai-python SDK suite against Go
make test-install   # verify install.sh and checksums
```

To run the SDK compatibility suite against a prebuilt binary:

```sh
python3 -m pip install -r compat/requirements.txt
CGO_ENABLED=0 go build -o ./bin/humangpt ./cmd/humangpt
HUMANGPT_BIN="$PWD/bin/humangpt" python3 -m pytest compat -q
```

## Layout

| Kind | Files | What they cover |
|---|---|---|
| Go unit & integration | `cmd/humangpt/*_test.go`, `internal/*/*_test.go` | Config loading, OpenAI request/envelope/SSE/embeddings wire formats, JSON Schema generation and validation (`internal/schema`), YAML rules (`internal/rules`), fixture record/replay (`internal/replay`), SQLite store, queue/parking/timeouts, HTTP `/v1` and `/api` server, Go operator client (`internal/client`), Bubble Tea TUI (`internal/tui`), and CLI commands. |
| SDK compat | `compat/test_sdk_compat.py` | Drives the real `humangpt serve` binary over HTTP using the official `openai` Python SDK, including tool calls, streaming errors, `/v1/embeddings`, `/v1/completions`, rules, and record/replay. |
| Installer script | `scripts/test_install.sh` | Tests `install.sh` syntax, archive download, version check, and rejected tampered checksums over a local HTTP server. |

## What to add

- Add Go unit or server tests alongside the package you change (`internal/*/*_test.go` or `cmd/humangpt/main_test.go`).
- Add an SDK compatibility test in `compat/test_sdk_compat.py` whenever a wire format or `/v1` behavior changes.
- Cover error paths (timeouts, discards, disconnects, bad payloads), not only happy paths.

## CI

[`.github/workflows/ci.yml`](../.github/workflows/ci.yml) runs two jobs on every pull request and push to `main`:

- **go (`Go vet, test, and SDK compat`):** Checks `gofmt`, runs `go vet` and `go test -race`, builds the static `CGO_ENABLED=0` binary, runs `humangpt rules check examples/rules.example.yaml`, lints `compat/` and `examples/` with `ruff`, and runs `pytest compat`.
- **distribution (`Distribution (install.sh & Docker)`):** Verifies `install.sh` with `scripts/test_install.sh`, checks `docker compose config -q`, builds the distroless `Dockerfile`, and smoke-tests `/healthz` and `POST /v1/embeddings`.

The `go` job enforces test-count floors (`MINIMUM_GO_TESTS` and `MINIMUM_COMPAT_TESTS`). Raise the matching floor in `.github/workflows/ci.yml` whenever you add tests.
