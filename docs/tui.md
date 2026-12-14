# Operator TUI

The Go binary includes a keyboard-driven terminal UI built with Bubble Tea. It runs the server
and TUI together by default, or attaches to a remote server over HTTP and SSE.

## Running modes

| Command | What it does |
|---|---|
| `humangpt` | Runs the `/v1` API server and the operator TUI in one process. |
| `humangpt serve` | Runs the headless API server without a UI (for Docker or CI). |
| `humangpt attach [url]` | Connects the TUI to a running server (defaults to `http://127.0.0.1:8000`). |

Pass `--operator name` (or set `HUMANGPT_OPERATOR`) to set the operator name shown on claims
and answers. When the server sets `OPERATOR_TOKEN`, pass `--token <token>` (or set
`OPERATOR_TOKEN`) when running `humangpt attach`.

## Tabs

- **1 Queue:** Pending requests on the left, prompt detail and reply box on the right. Press
  `Enter` or `i` to claim the selected request and start typing.
- **2 History:** Finished requests with their saved responses. Press `R` to move a finished
  request back into the pending queue.
- **3 Templates:** Create, edit, and delete reusable answers. Press `T` in the Queue tab (or
  `Ctrl+T` while typing) to insert one into a reply.
- **4 Settings:** Toggle the default stream mode (`word-chunk` vs `once`), adjust the live
  chunk delay (`+` / `-`), and manage model entries.

## Live typing (`word-chunk` vs `once`)

- **`word-chunk` (streaming requests):** As you type, each completed word (followed by a space
  or newline) locks in the "Sent" bar and streams immediately to the waiting client. Press
  `Ctrl+S` or `Alt+Enter` to send any remaining text and finish the stream.
- **`once` (or non-streaming requests):** Type freely and press `Ctrl+S` or `Alt+Enter` to
  send the full reply at once.

## Keybindings

| Context | Key | Action |
|---|---|---|
| Global | `1` – `4` | Switch tabs (Queue, History, Templates, Settings) |
| Global | `?` | Open or close help |
| Global | `q`, `Ctrl+C` | Quit |
| Queue | `j` / `k`, `↑` / `↓` | Move between pending requests |
| Queue | `Enter`, `i` | Claim and focus the reply box |
| Queue | `T` | Open template picker |
| Queue | `r` | Toggle raw request JSON |
| Queue | `c` | Claim request |
| Queue | `d` | Discard request (`503` to client) |
| Queue | `x` | Force timeout (`504` to client) |
| Queue / History | `/` | Filter list (`Enter` applies, `Esc` clears) |
| Queue / History | `PgUp` / `PgDn`, `K` / `J` | Scroll detail pane |
| Reply box | `Ctrl+S`, `Alt+Enter` | Send answer |
| Reply box | `Ctrl+T` | Insert template |
| Reply box | `Esc` | Stop typing (keeps draft) |
| History | `R` | Return finished request to queue |
| Templates | `n`, `e` / `Enter`, `d` | New, edit, or delete template |
| Settings | `m` / `Space` / `Enter` | Toggle default stream mode |
| Settings | `+` / `-` | Change chunk delay by 25 ms |
| Settings | `n`, `e`, `d` | Add, edit, or delete model metadata |
