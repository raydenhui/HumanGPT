# HumanGPT

[![CI](https://github.com/raydenhui/HumanGPT/actions/workflows/ci.yml/badge.svg)](https://github.com/raydenhui/HumanGPT/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**A human-in-the-loop, OpenAI-compatible mock API for QA and testing.**

No model writes the answers. Every request to `/v1` is saved and parked in a queue. You answer it
from a terminal UI (or automate repeat cases with YAML rules and recorded fixtures), and the caller
gets the exact OpenAI wire format back.

> [!NOTE]
> HumanGPT is a testing tool. Do not expose it on an untrusted network without authentication in
> front.

## Features

- **Single static binary & Docker:** Zero runtime dependencies (`CGO_ENABLED=0`) for Linux, macOS,
  and Windows with built-in SQLite, or run headless in Docker Compose.
- **Keyboard & mouse TUI:** Queue, History, Templates, and Settings tabs; clickable tabs, rows,
  reply box, modals, and footer actions; pane-aware drag-to-highlight copying (`y` or right-click);
  live `word-chunk`, `char-chunk`, and `once` streaming with inline highlighted sent text; and
  multi-operator support with `humangpt attach`.
- **Vision & inline image viewer:** Accepts `image_url`, `input_image`, and `image` parts (HTTP
  URLs and base64 `data:` URIs), advertises vision capabilities on `/v1/models`, renders inline
  half-block previews in the TUI, zooms in the Image Viewer (`v`), and opens images externally
  (`o`).
- **Schema-aware tool calls & structured output:** Scrollable split-pane tool picker and wrapped
  multiline form with full tool descriptions, dynamic `Ctrl+G` examples, raw JSON / external
  editor (`Ctrl+E` with OS defaults on Windows, macOS, and Linux), JSON Schema validation, parallel
  tool calls, and `response_format` checks.
- **Automation, export & error injection:** Multi-turn YAML rules (`auto`, `suggest`, `once`,
  `auto_json`, `{{last_tool_result}}`, live pause and reload), session record/replay, one-key
  History export (`E`) and resend (`f`), error presets (`429` with `Retry-After`, `500`, `400`,
  `401`, `length`, `content_filter`, slow stream, mid-stream drop), custom HTTP status or chunk
  delay, per-model capability overrides, and live API key, timeout, and theme settings.
- **OpenAI wire compatibility & CLI:** `/v1/models`, `/v1/chat/completions`, `/v1/responses`
  (including `previous_response_id`, `GET`/`DELETE`, and optional reasoning output with
  `reasoning_tokens`), `/v1/completions`, and `/v1/embeddings`, plus `queue`, `reply`, and
  `db prune` CLI commands, tested against the official `openai` Python SDK.

## Install

```sh
# Linux / macOS single binary
curl -fsSL https://raw.githubusercontent.com/raydenhui/HumanGPT/main/install.sh | sh

# Or install with Go 1.24+ (Linux / macOS / Windows)
go install github.com/raydenhui/HumanGPT/cmd/humangpt@latest
```

Windows and prebuilt archives for all platforms are on
[GitHub Releases](https://github.com/raydenhui/HumanGPT/releases).

### Docker Compose

```sh
git clone https://github.com/raydenhui/HumanGPT.git
cd HumanGPT
docker compose up -d          # starts the headless API server on :8000
docker compose run --rm tui   # opens the TUI attached to the server
```

`docker compose up -d` starts `humangpt serve` in the background with persistent SQLite storage in a
Docker volume. Once it is up, run `docker compose run --rm tui` (or `humangpt attach
http://127.0.0.1:8000` from a local binary) to answer requests, and point your client at
`http://127.0.0.1:8000/v1`. Run `docker compose down` to stop the server.

See [docs/install.md](docs/install.md) for checksums, direct `docker run`, and building from
source.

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

- [Install](docs/install.md): binary install, `install.sh`, GitHub Releases, and Docker Compose
- [Operator TUI](docs/tui.md): tabs, streaming modes, mouse controls, tool forms, and keybindings
- [Automation](docs/automation.md): YAML rules, record/replay fixtures, and error injection
- [API reference](docs/api.md): `/v1` routes, errors, usage estimate, and streaming formats
- [Operator API](docs/operator-api.md): `/api/*` JSON and SSE routes for `humangpt attach`
- [Configuration](docs/configuration.md): environment variables, CLI flags, and security

## License

[MIT](LICENSE)
