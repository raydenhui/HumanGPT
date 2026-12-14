# Operator UI

The operator UI is a React + Tailwind single-page app. Its source is in `ui/`. The build is
committed to `humangpt/web/static/dist` and served by the FastAPI app, so running HumanGPT needs
no Node toolchain. The UI talks to JSON routes under `/api/*` and gets live updates over SSE from
`/events`.

The top bar has one tab per page and a live count of pending requests.

## Pages

- **Queue** (`/`): a list of pending requests on the left and the selected request on the
  right. Each item shows its state, model, a snippet, tool tags, vision and stream flags, who
  claimed it, and its age. The list updates live. Link to one request with `/?request=<id>`.
- **Request detail**: the message chain, images shown inline, tool schemas, generation
  parameters, a raw JSON toggle, and the answer box. The answer form follows the request's
  stream mode: an explicit `stream_mode` on the request wins, otherwise the Settings default.
  - **word-chunk** shows the live form. Finished words lock as they are sent; `Shift+Enter`
    finishes the answer.
  - **once** shows a plain submit form with an **Insert template** menu.
  - The client's `stream` flag does not change which form is shown.
  - A draft answer is saved per request in `localStorage`.
  - Either form can mark the reply as a tool call, with a function name and JSON arguments.
- **History** (`/history`): requests that are finished, with the request JSON, the response
  envelope, `finish_reason`, usage, and who answered and when.
- **Templates** (`/templates`): create, edit, delete, and copy canned answers. On a request in
  `once` mode you can insert a template from the answer form without opening this page.
- **Settings** (`/settings`): a **Copy API URL** button, the default stream mode and chunk
  delay, and the model editor. Add model ids and set a `description` or `pricing` per model.
  These are merged with `models.json` and served by `/v1/models`.

## Claims and races

- **Soft claim.** Opening a pending request records who claimed it and when, and shows a badge.
  Anyone can take it over with the claim button. Nothing is locked.
- **Two answers at once.** Only the first answer moves the request out of `pending`. The second
  gets `409 request_not_pending`. Each request has exactly one response row, and the waiting
  client wakes exactly once.

## Working on the UI

```sh
cd ui
npm install
npm run dev      # Vite dev server
npm test         # unit tests for the plain JS modules (node --test)
npm run build    # writes humangpt/web/static/dist
```

Commit the rebuilt `humangpt/web/static/dist` together with the `ui/src` change. Keep logic
that can be tested, such as word locking (`wordlock.js`) and request view shaping
(`requestview.js`), in plain `.js` modules with a `*.test.js` file next to them.
