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
| `OPENAI_API_KEY` | *(unset)* | Unset: any Bearer key, or none, is accepted. Set: `/v1/*` calls must send exactly this key or get `401 invalid_api_key`. The UI and `/api/*` never need a key. |
| `MOCK_REQUEST_TIMEOUT_S` | `600` | How long a request may wait before its client gets `504 request_timeout`. `0` turns the timeout off. |
| `MOCK_STREAM_CHUNK_DELAY_MS` | `0` | Pause between words in `word-chunk` streaming. `0` sends each word as fast as the operator types. |
| `MOCK_STREAM_MODE` | `word-chunk` | Default stream mode, `word-chunk` or `once`. The Settings page can change it. |
| `MODELS_CONFIG` | `models.json` | JSON model list: `{"models": [{"id", "created", "owned_by"}]}`. |
| `CORS_ORIGINS` | `*` | Comma-separated allowed origins. The UI is same-origin, so this only matters for JavaScript on another origin. |
| `UI_SSE_KEEPALIVE_S` | `25` | Keepalive interval for the UI's `/events` stream. |
| `UI_POLL_INTERVAL_S` | `10` | Reserved for a polling fallback in the UI. |

## Command line

```
humangpt [--host HOST] [--port PORT] [--env-file PATH] [--workers 1]
```

`--workers` must be `1`. See [architecture.md](architecture.md#one-worker-only).

## Security

HumanGPT is a testing tool. It binds to `127.0.0.1` by default and has no authentication beyond
the optional static API key, and the operator UI has none at all. Do not expose it on a public
or shared network without a reverse proxy and real authentication in front of it.

The server never fetches image URLs from requests. The operator's browser loads them, so there
is no server-side request forgery path.
