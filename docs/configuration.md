# Configuration

Settings come from environment variables or a `.env` file. Start from `.env.example`. Process
environment variables win over the file. Pass a different file with
`humangpt --env-file path/to/.env`. Where it makes sense, `0` or an empty value turns a feature
off.

| Variable | Default | Meaning |
|---|---|---|
| `HOST` | `127.0.0.1` | Bind address. `--host` overrides it. |
| `PORT` | `8000` | Bind port. `--port` overrides it. |
| `DB_PATH` | `data/humangpt.db` | SQLite file. Missing folders are created. |
| `OPENAI_API_KEY` | *(unset)* | Unset: any Bearer key, or none, is accepted. Set: `/v1/*` calls must send exactly this key or get `401 invalid_api_key`. |
| `OPERATOR_TOKEN` | *(unset)* | Optional Bearer token required for `/api/*` and `humangpt attach`. Needed when binding to `0.0.0.0` outside localhost. |
| `MOCK_REQUEST_TIMEOUT_S` | `600` | How long a request may wait before its client gets `504 request_timeout`. `0` turns the timeout off. |
| `MOCK_STREAM_CHUNK_DELAY_MS` | `0` | Pause between words or chunks while streaming. `0` sends right away. |
| `MOCK_CHAR_GRACE_MS` | `250` | Grace delay before locking characters in `char-chunk` mode. `0` locks at once. |
| `MOCK_STREAM_MODE` | `word-chunk` | Default stream mode: `word-chunk`, `char-chunk`, or `once`. Settings can change it live. |
| `MODELS_CONFIG` | `models.json` | JSON model list: `{"models": [{"id", "created", "owned_by", "vision", "tool_use", "max_model_len"}]}`. |
| `RULES_FILE` | *(unset)* | Path to a YAML rules file (`--rules` overrides it). See [automation.md](automation.md). |
| `RECORD_DIR` | *(unset)* | Directory where answered requests are written as JSON fixtures (`--record` overrides it). |
| `REPLAY_DIR` | *(unset)* | Directory of recorded JSON fixtures replayed automatically (`--replay` overrides it). |
| `CORS_ORIGINS` | `*` | Comma-separated allowed origins for browser clients calling `/v1` or `/api` directly. |
| `UI_SSE_KEEPALIVE_S` | `25` | Keepalive interval for the `/api/events` SSE stream. |

## Command line

```sh
humangpt [--host HOST] [--port PORT] [--db PATH] [--models PATH] [--rules FILE] [--record DIR] [--replay DIR] [--operator NAME] [--no-mouse] [--env-file PATH]
humangpt serve [same server flags]
humangpt attach [url] [--token TOKEN] [--operator NAME] [--no-mouse]
humangpt queue list [--url URL] [--token TOKEN] [--done] [--status STATE] [--endpoint PATH] [--q TEXT] [--limit N] [--json]
humangpt queue show <id> [--url URL] [--token TOKEN] [--json]
humangpt reply <id> [--url URL] [--token TOKEN] [--text TEXT | --text-file FILE] [--reasoning TEXT] [--tool NAME --args JSON] [--error STATUS] [--discard] [--timeout]
humangpt db prune [--env-file PATH] [--db PATH] [--older-than 7d] [--vacuum]
humangpt rules check <file>
```

Pass `--no-mouse` on `humangpt` or `humangpt attach` to disable TUI mouse capture when you prefer
native terminal text selection.

## Security

HumanGPT is a testing tool. It binds to `127.0.0.1` by default and has no authentication beyond
the optional static API key, and the operator UI has none at all. Do not expose it on a public
or shared network without a reverse proxy and real authentication in front of it.

The server never fetches image URLs from requests. The operator's browser loads them, so there
is no server-side request forgery path.
