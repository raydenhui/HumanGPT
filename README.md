# HumanGPT

[![CI](https://github.com/raydenhui/HumanGPT/actions/workflows/ci.yml/badge.svg)](https://github.com/raydenhui/HumanGPT/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**A human-in-the-loop, OpenAI-compatible mock API for QA and testing.**

No model writes the answers. Every request to `/v1` is saved and parked in a queue. You answer it
from a keyboard-driven terminal UI (or automate repeat cases with YAML rules and recorded
fixtures), and the caller gets the exact OpenAI wire format back.

> [!WARNING]
> **AI-generated project.** Most of this code was written by an AI coding assistant. Read and check
> it before relying on it in sensitive environments. Please
> [open an issue](https://github.com/raydenhui/HumanGPT/issues) if you find a bug.
>
> HumanGPT is a testing tool. Do not expose it on an untrusted network without authentication in
> front.

## Features

- **Single static binary:** Zero runtime dependencies (`CGO_ENABLED=0`), SQLite storage built in,
  or run in Docker with `docker compose up -d`.
- **Keyboard-first TUI:** Queue, History, Templates, and Settings tabs; live `word-chunk` or `once`
  streaming; multi-operator support with `humangpt attach`.
- **Schema-aware tool calls & structured output:** Pick tools from the request, fill generated
  schema forms or open `$EDITOR`, validate JSON arguments, send parallel calls, and check
  `response_format` schemas.
- **Automation & error injection:** YAML rules (`auto` and `suggest`), session record and replay,
  plus one-key error presets (`429` with `Retry-After`, `500`, `400`, `401`, `length`,
  `content_filter`, slow stream, mid-stream drop).
- **OpenAI wire compatibility:** `/v1/models`, `/v1/chat/completions`, `/v1/responses`,
  `/v1/completions`, and `/v1/embeddings`, tested against the official `openai` Python SDK.

## Install

```sh
# Linux / macOS single binary
curl -fsSL https://raw.githubusercontent.com/raydenhui/HumanGPT/main/install.sh | sh

# Or run with Docker Compose
docker compose up -d
```

See [docs/install.md](docs/install.md) for GitHub Releases archives, `go install`, and Compose
attached TUI instructions.

## Quick start

Run `humangpt`, then point any OpenAI SDK client at `http://127.0.0.1:8000/v1`:

```python
from openai import OpenAI

client = OpenAI(api_key="any-key-works-locally", base_url="http://127.0.0.1:8000/v1")
reply = client.chat.completions.create(
    model="human-gpt",
    messages=[{"role": "user", "content": "Hello?"}],
)  # waits here until you answer in the TUI (or a rule matches)
print(reply.choices[0].message.content)
```

See [`examples/sdk_quickstart.py`](examples/sdk_quickstart.py) and
[`examples/rules.example.yaml`](examples/rules.example.yaml).

## Documentation

- [Install](docs/install.md): binary install, `install.sh`, GoReleaser archives, and Docker Compose
- [Operator TUI](docs/tui.md): modes, tabs, tool forms, error menu, and keybindings
- [Automation](docs/automation.md): YAML rules, record/replay fixtures, and error injection
- [API reference](docs/api.md): `/v1` routes, errors, usage estimate, and streaming formats
- [Operator API](docs/operator-api.md): `/api/*` JSON and SSE routes for `humangpt attach`
- [Configuration](docs/configuration.md): environment variables, CLI flags, and security
- [Architecture](docs/architecture.md): package layout, data model, request states, and adding endpoints
- [Testing](docs/testing.md): Go tests, SDK compat suite, installer checks, and CI
- [AGENTS.md](AGENTS.md): guide for contributors and coding agents

## Development

```sh
make build           # build static binary to bin/humangpt
make lint            # gofmt check + go vet
make test            # go vet + go test -race
make test-compat     # run openai-python SDK suite against Go binary
make test-install    # verify install.sh against a local archive + checksums
```

## License

[MIT](LICENSE)
