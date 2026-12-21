# Operator TUI

The Go binary includes a keyboard-driven terminal UI built with Bubble Tea. It runs the server
and TUI together by default, or attaches to a remote server over HTTP and SSE.

## Running modes

| Command | What it does |
|---|---|
| `humangpt` | Runs the `/v1` API server and the operator TUI in one process. |
| `humangpt serve` | Runs the headless API server without a UI (for Docker or CI). |
| `humangpt attach [url]` | Connects the TUI to a running server (defaults to `http://127.0.0.1:8000`). |
| `humangpt queue list\|show ...` | Inspects pending or finished requests from the command line. |
| `humangpt reply <id> [flags]` | Answers, discards, times out, or injects an error on a request from the command line. |
| `humangpt db prune [flags]` | Deletes old finished requests from SQLite (with optional `--vacuum`). |
| `humangpt rules check <file>` | Validates a YAML rules file and exits non-zero on error. |

Pass `--rules <file>`, `--record <dir>`, or `--replay <dir>` on `humangpt` or `humangpt serve` to
enable rules or fixture record/replay (see [docs/automation.md](automation.md)). When auto rules
are active, the TUI header shows `rules: N auto`. Queue items tag endpoints as `chat`, `resp`, or
`cmpl`.

Pass `--operator name` (or set `HUMANGPT_OPERATOR`) to set the operator name shown on claims
and answers. Pass `--no-mouse` on `humangpt` or `humangpt attach` to disable mouse capture and use
native terminal text selection. When the server sets `OPERATOR_TOKEN`, pass `--token <token>` (or
set `OPERATOR_TOKEN`) when running `humangpt attach`.

## Tabs

- **1 Queue:** Pending requests on the left (with live age, timeout countdown when enabled, and
  `[no client]` if no HTTP caller is waiting), prompt detail and reply box on the right. Press
  `Enter` or `i` to claim the selected request and start typing. Press `R` (or `Ctrl+R` while
  typing) to attach optional reasoning / thinking text.
- **2 History:** Finished requests with their saved responses. Press `F` to cycle status filters,
  `L` to load 200 more rows, `C` to clear finished history, and `R` to move a finished request
  back into the pending queue (after confirmation).
- **3 Templates:** Create, edit, and delete reusable answers. Press `T` in the Queue tab (or
  `Ctrl+T` while typing) to insert one into a reply.
- **4 Settings:** Cycle stream mode (`word-chunk`, `char-chunk`, `once`), adjust chunk delay
  (`+` / `-` or `D` presets), cycle char grace delay (`g`), edit live timeout (`t`), cycle theme
  (`p`), toggle bell (`b`), configure `/v1/*` API key (`a` / `v` / `Y`), view quick snippets (`c`),
  pause or reload rules (`u` / `R`), and manage model entries and capability flags (`vision`,
  `tool_use`, `max_model_len`).

## Live typing (`word-chunk`, `char-chunk`, `once`)

Press `m` in **1 Queue** (or **4 Settings**) to switch the stream typing mode for the current
and future requests:

- **`word-chunk` (streaming requests):** As you type, each completed word (followed by a space
  or newline) locks inline with a highlighted background and streams immediately to the waiting
  client. Locked text and spaces stay visible in place and cannot be edited. Press `Ctrl+S` or
  `Alt+Enter` to send any remaining text and finish the stream.
- **`char-chunk` (streaming requests with typo grace delay):** Characters wait in the reply box
  for `char_grace_ms` (default `250` ms) before locking inline with a highlighted background and
  streaming. You can press Backspace to fix wrong characters before the delay expires.
- **`once` (or non-streaming requests):** Type freely and press `Ctrl+S` or `Alt+Enter` to
  send the full reply at once.

## Tool calls and structured output

- **Tool picker (`t`):** Lists the tools offered in the request on the left and shows the
  selected tool's full tutorial and parameters in a scrollable right-hand pane (`Tab` / `l` /
  `PgUp` / `PgDn` / mouse wheel). If `tool_choice` forces a
  function, that tool is preselected and marked `[forced]`. If `tool_choice` is `none`, tool
  calls are disabled. If `tool_choice` is `required` or forces a tool, plain text replies are
  blocked until you stage a tool call. If the request sets `parallel_tool_calls: false`, the
  modal shows `[single tool call]` and blocks staging a second call.
- **Schema form (`Enter` on a tool):** Shows one field per property from the tool's JSON Schema on
  the left (required fields marked `*`), and the focused field's description plus the full tool
  tutorial in the scrollable right-hand pane (`PgUp` / `PgDn` / `Ctrl+U` / `Ctrl+D` / mouse wheel).
  The focused field expands into a wrapped multiline editor. Press `Tab` / `Shift+Tab` (or
  `↑` / `↓` at field edges) to move between fields, `←` / `→` (or `Ctrl+N`) to cycle enum values,
  `Ctrl+G` to fill dynamic examples based on field names and schema types, `Ctrl+J` to switch
  between the form and raw JSON (with all attributes included), or `Ctrl+E` to edit all attributes
  in an external editor (`$VISUAL`, `$EDITOR`, or an OS default such as `nvim`, `code --wait`, or
  `notepad` on Windows).
- **Validation and parallel calls:** Arguments are checked against the tool's JSON Schema before
  staging or sending. Press `g` in the picker for a quick generated call, `Ctrl+A` in the form
  to stage one call and add another, `x` in the picker to undo the last staged call, and
  `Ctrl+S` to send all staged calls together.
- **Structured output (`G` or `Ctrl+G`):** When a request asks for `response_format`
  (`json_object` or `json_schema`), press `G` (or `Ctrl+G` while typing) to fill a matching
  JSON skeleton. Sending checks the reply against the schema.

## Mouse controls and text selection

- **Click navigation:** Click tabs in the header, rows in Queue / History / Templates / Settings,
  reply boxes, reasoning badge, tool picker items (double-click to open the form), tool form
  fields, modal options, and footer shortcut buttons. Click outside an open modal to close or go
  back.
- **Scroll:** Use the mouse wheel over lists or prompt / tool description panes.
- **Highlight and copy:** Click and drag inside the prompt detail pane or the tool description
  pane to highlight text within that pane. Press `y`, right-click, or click `copy selection` in
  the footer to copy the highlighted text. Press `Esc` to clear the highlight.
- **Disable mouse capture:** Start with `--no-mouse` when you want native terminal selection.

## Keybindings

Destructive actions (`d` discard/delete, `D` discard all, `x` timeout, `C` clear history,
`R` requeue) open a confirmation modal. Press `y`, `Enter`, or repeat the action key to confirm,
or press `n` / `Esc` to cancel.

Long `system`/`developer` prompts and large tool lists (more than 3 tools or 400 description
characters) collapse automatically in the detail pane. Multi-turn requests auto-scroll to the
latest message when opened.

| Context | Key | Action |
|---|---|---|
| Global | `1` – `4` | Switch tabs (Queue, History, Templates, Settings) |
| Global | `?` | Open or close help |
| Global | `q`, `Ctrl+C` | Quit |
| Queue | `j` / `k`, `↑` / `↓` | Move between pending requests |
| Queue | `Enter`, `i` | Claim and focus the reply box |
| Queue | `m` | Cycle stream mode (`word-chunk` → `char-chunk` → `once`) |
| Queue | `z` | Expand or shrink the reply box |
| Queue | `R` | Edit optional reasoning / thinking draft |
| Queue | `t` | Open tool-call picker |
| Queue | `e` | Open error and edge-case menu (`1`-`8` presets, or `9` for custom HTTP status / stream delay) |
| Queue | `a` | Accept the current rule suggestion into the reply box (or inject suggested error) |
| Queue | `y` | Copy request detail or raw JSON to clipboard |
| Queue | `v` | Open Image Viewer modal (`←`/`→` switch images, `o` open externally) |
| Queue | `o` | Open inline `data:` (PNG, JPEG, GIF, WebP, SVG) or HTTP image in external viewer |
| Queue | `G` | Generate JSON skeleton for `response_format` |
| Queue | `T` | Open template picker |
| Queue | `r` | Toggle raw request JSON |
| Queue | `s` / `S` | Expand or collapse long system prompt / tool list |
| Queue | `c` | Claim request |
| Queue | `d` | Discard request (`503` to client, with confirmation) |
| Queue | `D` | Discard all pending requests (`503` to clients, with confirmation) |
| Queue | `x` | Force timeout (`504` to client, with confirmation) |
| Queue / History | `/` | Filter list (`Enter` applies, `Esc` clears) |
| Queue / History | `Tab`, `l`, `→` | Focus prompt detail pane for scrolling (`Esc` / `Tab` / `h` returns) |
| Queue / History | `PgUp` / `PgDn`, `Ctrl+U` / `Ctrl+D`, `K` / `J`, mouse wheel | Scroll prompt detail pane (`j`/`k`/`↑`/`↓`/`g`/`G` when detail focused) |
| Reply box | `Ctrl+S`, `Alt+Enter` | Send answer |
| Reply box | `Ctrl+R` | Edit optional reasoning / thinking draft |
| Reply box | `Ctrl+E` | Edit reply draft in external editor |
| Reply box | `Alt+z` | Expand or shrink the reply box |
| Reply box | `Ctrl+T` | Insert template |
| Reply box | `Ctrl+G` | Generate JSON skeleton for `response_format` |
| Reply box | `Esc` | Stop typing (keeps draft) |
| Tool picker | `Enter` / `g` / `x` / `Ctrl+S` | Edit args / auto-gen call / undo staged / send staged calls |
| Tool picker | `Tab` / `l` / `J` / `K` / `PgUp` / `PgDn` / mouse wheel | Focus or scroll tool tutorial pane |
| Tool form | `Tab`, `←` / `→` | Move field / cycle enum value |
| Tool form | `PgUp` / `PgDn` / `Ctrl+U` / `Ctrl+D` / mouse wheel | Scroll field and tool tutorial pane |
| Tool form | `Ctrl+G` / `Ctrl+J` / `Ctrl+E` | Auto-gen examples / toggle raw JSON / open external editor |
| Tool form | `Ctrl+A` / `Ctrl+S` | Stage call and add another / stage and send |
| History | `F` | Cycle exact status filter (`answered`, `streamed`, `errored`, `discarded`, `timed_out`, `interrupted`, all) |
| History | `L` | Load 200 more finished requests |
| History | `C` | Clear all finished history (with confirmation) |
| History | `E` | Export answered request as YAML rule or replay fixture (writes on the server, works over `humangpt attach`) |
| History | `f` | Resend request back into the live queue |
| History | `s` / `S` | Expand or collapse long system prompt / tool list |
| History | `y` / `v` / `o` | Copy detail / open Image Viewer modal / open image in external viewer |
| History | `R` | Return finished request to queue (with confirmation) |
| Templates | `n`, `e` / `Enter`, `d` | New, edit, or delete template (delete confirms) |
| Settings | `m` / `Space` / `Enter` | Cycle stream mode (`word-chunk` → `char-chunk` → `once`) |
| Settings | `+` / `-`, `D` | Change chunk delay by 25 ms, or cycle presets (`0`/`150`/`300`/`500`/`1000` ms) |
| Settings | `g` | Cycle `char-chunk` grace delay (`0`/`150`/`250`/`350`/`500`/`1000` ms) |
| Settings | `t` | Edit default request timeout (seconds, `0` disables) |
| Settings | `p` / `b` | Cycle theme (`dark` / `light` / `high-contrast`) / toggle terminal bell |
| Settings | `a` / `v` / `Y` | Edit or clear `/v1/*` API key / show or hide / copy API key |
| Settings | `c` | Open pre-filled Python SDK and `curl` snippets (`1`/`y` or `2` to copy) |
| Settings | `u` / `R` | Pause or resume YAML rules / reload rules file from disk |
| Settings | `n`, `e`, `d` | Add, edit (`description`, `pricing`, `max_model_len`, `vision`, `tool_use`), or delete model metadata (delete confirms) |
