# HumanGPT

[![CI](https://github.com/raydenhui/HumanGPT/actions/workflows/ci.yml/badge.svg)](https://github.com/raydenhui/HumanGPT/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue.svg)](LICENSE)

**A human-in-the-loop, OpenAI-compatible mock API for QA and testing.**

No model writes the answers. Every request to the `/v1` API is saved and parked in a queue. A
person answers it in a web UI, and the reply goes back to the caller in the OpenAI response
shape. Use it to test SDK wiring, prompts, tool calls, streaming, and vision input, with saved
templates for repeatable regression tests.

> [!WARNING]
> **AI-generated project.** Most of this code was written by an AI coding assistant. It is open
> source so you can read, check, and adapt it, but use it with care: the wire formats, edge
> cases, and security have not been fully checked. Please
> [open an issue](https://github.com/raydenhui/HumanGPT/issues) if you find a bug.
>
> It is a testing tool. Do not run it on an untrusted network or expose it publicly without a
> reverse proxy and authentication in front.

## Features

- `GET /v1/models`, `POST /v1/chat/completions`, and `POST /v1/responses`, compatible with the
  official `openai` SDK.
- Streaming that sends each word as the operator types it, or the whole answer at once.
- Tool-call answers, vision input (`image_url` and `input_image`), and OpenAI-style errors.
- Operator UI with a live queue, request history, answer templates, and a model editor.
- One process, one SQLite file. No Node needed to run it.

## Install

Python 3.11 or newer.

```sh
# Run without installing (needs pipx)
pipx run --spec git+https://github.com/raydenhui/HumanGPT humangpt

# Or install into the current environment
pip install git+https://github.com/raydenhui/HumanGPT
humangpt
```

From a checkout:

```sh
python -m venv .venv && source .venv/bin/activate
pip install -e ".[dev]"
cp .env.example .env     # optional
make run                 # or: humangpt
```

## Quick start

Start the server, then open the operator UI at <http://127.0.0.1:8000/>. Point any OpenAI client
at `http://127.0.0.1:8000/v1`:

```python
from openai import OpenAI

client = OpenAI(api_key="any-key-works-locally", base_url="http://127.0.0.1:8000/v1")
reply = client.chat.completions.create(
    model="human-gpt",
    messages=[{"role": "user", "content": "Hello?"}],
)  # waits here until someone answers in the UI
print(reply.choices[0].message.content)
```

See [`examples/sdk_quickstart.py`](examples/sdk_quickstart.py) for streaming, tool calls, and
the Responses API.

## Documentation

- [API reference](docs/api.md): routes, errors, usage numbers, and streaming formats
- [Operator UI](docs/operator-ui.md): pages, claims, and working on the UI
- [Configuration](docs/configuration.md): environment variables, CLI, and security
- [Architecture](docs/architecture.md): request flow, data model, restarts, and adding an endpoint
- [Testing](docs/testing.md): test layout, fixtures, and CI
- [AGENTS.md](AGENTS.md): guide for contributors and coding agents

## Development

```sh
make lint            # ruff
python -m pytest -q  # Python tests
make test-ui         # UI unit tests (Node 20+)
make build-ui        # rebuild the committed UI bundle after changing ui/
```

## License

[MIT](LICENSE)
