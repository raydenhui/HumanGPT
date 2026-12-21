# Automation: rules, record/replay, and error injection

HumanGPT lets you automate repeat answers, replay recorded sessions, and inject errors without a real model.

## YAML rules (`--rules`)

Pass `--rules path/to/rules.yaml` (or set `RULES_FILE`) when starting `humangpt` or `humangpt serve`. Validate a file before running it:

```sh
humangpt rules check rules.yaml
```

A rules file has an `unmatched` policy and an ordered `rules` list:

```yaml
unmatched: wait # wait (default), error (503 no_matching_rule), or default
default_reply: "No rule matched."

rules:
  - name: greet
    mode: auto # auto (default) or suggest
    once: false # true: match only once until rules reload
    match:
      endpoint: /v1/chat/completions
      model: "*"
      user_regex: "^hello (.+)$"
      system_regex: ""
      tool_result_regex: ""
      last_role: user # system, developer, user, assistant, or tool
      has_tool: get_weather
      tool_choice: required
      has_images: false
      min_messages: 0
      max_messages: 0
      turn: 0 # 1-based user turn count (0 = any)
    delay_ms: 0
    chunk_delay_ms: 0
    reply:
      text: "Hi {{match.1}} on {{model}}"
      reasoning: "" # optional reasoning_content / reasoning summary
      finish_reason: stop # stop or length
      refusal: ""
      auto_json: false # true: generate JSON from response_format schema
```

### Modes

- **`auto`:** Answers the request immediately without parking in the queue. The TUI header shows `rules: N auto`.
- **`suggest`:** Parks the request as normal and attaches the matched answer as a suggestion banner. Press `a` in the Queue tab to load it into the composer (or inject a suggested error).

### Template variables

`reply.text`, `reply.reasoning`, and `reply.refusal` support these variables:

- `{{last_user}}`: the last user message text
- `{{last_tool_result}}`: the last tool message text
- `{{model}}`: the request's `model` field
- `{{endpoint}}`: the request path (`/v1/chat/completions`, `/v1/responses`, `/v1/completions`)
- `{{match.0}}`, `{{match.1}}`, ...: regex match and capture groups from `user_regex`

### Tool call rules

A rule can return one `tool_call` or multiple `tool_calls`. Set `auto_args: true` to fill arguments from the request's JSON Schema, or pass `arguments` explicitly:

```yaml
  - name: weather-tool
    mode: auto
    match:
      has_tool: get_weather
    tool_call:
      name: get_weather
      auto_args: true
```

### Error rules

A rule can inject an HTTP error or drop a stream instead of replying:

```yaml
  - name: trigger-429
    mode: auto
    match:
      user_regex: "rate limit"
    error:
      status: 429
      code: rate_limit_exceeded
      message: Slow down
      retry_after_s: 5
```

Set `drop_mid_stream: true` under `error` to abort a stream after its first delta frame.

## Record and replay (`--record`, `--replay`)

Record operator answers to JSON fixture files and replay them without a human in CI:

```sh
# Record a live session
humangpt --record ./fixtures

# Replay recorded answers in headless mode
humangpt serve --replay ./fixtures
```

Env vars `RECORD_DIR` and `REPLAY_DIR` set the same paths.

Each answered request writes a `NNNN_<request_id>.json` file containing the endpoint, model, last user message, prompt hash, and normalized answer. When replaying, HumanGPT tries:

1. The next unused fixture with the same `prompt_hash`
2. Any remaining fixture with matching `(endpoint, last_user)`

Matched requests get the recorded answer right away (streamed or non-streamed as requested) and do not park in the queue.

## Error and edge-case injection

Inject errors either through YAML rules, `POST /api/requests/{id}/error`, or the `e` key in the TUI Queue tab:

- HTTP `429` (`Retry-After` header), `500`, `400`, `401`
- `finish_reason: length` (truncated completion)
- `content_filter` refusal
- Slow streaming (`chunk_delay_ms`, e.g. `120` ms per word)
- Mid-stream connection drop (`drop_mid_stream: true`)
