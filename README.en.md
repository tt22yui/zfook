# zfook · 泽波笔记

[简体中文](README.md) | **English**

**Complex notes, folded down to a single page.**

Single-user · plain Markdown on disk · minimal quick-capture · self-hosted with Docker

## What it is

A note-taking tool built for exactly one person. No black-box database, no subscriptions, no
cloud lock-in — every note you write is a `.md` file sitting in the directory you mount. Version
it with `git` whenever you like, or open it directly in Obsidian or VSCode.

## The name

- **泽波笔记** (zé bō bǐ jì) — the Chinese name is unchanged. `z` for 泽, `foil` for 波, a pair
  you can call out loud and still recognize each other by; 泽 also carries the sense of soaking
  and polishing — the complex is softened first, then pressed thin.
- **zfook** — `zfoilbook` compressed to five letters: `z` + `f` (foil) + `ook` (book). Brand and
  code identifiers are one and the same now: `zfook` (module, image, CLI, env vars).

## Features (v0.2.7)

- [x] **Read first, click to edit**: an existing note opens silently locked (no caret, no auto-focus, no mobile keyboard); hovering the body shows only a faint "click to edit" hint, and clicking anywhere in the body unlocks and places the caret at the click point; `Esc` / losing focus locks it again. New drafts are never locked and are focused directly for quick capture. Auto-saves every 5 minutes (1/5/10/30 configurable), and saves immediately when the cursor leaves the editor, you switch away, or press `Ctrl+S`
- [x] Clickable save button showing saved / save / saving / empty states, handy for manual saving on mobile
- [x] **Dedicated title bar** in the editor meta row: edit the note title directly; a new note starts with an empty title, and saving with an empty title falls back to the first 30 characters of the first non-empty body line (Markdown stripped); the browser tab title shows `note title · 泽波笔记`
- [x] Hierarchical directory tree on the left with drag-and-drop reordering and moving (notes and folders; drag has a movement threshold and suppresses the follow-up click for 300ms so folders are not accidentally expanded); **clicking a folder row selects it and expands / collapses it** (the caret only toggles, selection is untouched; expanded state persists); the `+` on a folder row creates a subfolder in place; right-clicking a folder offers new subfolder / rename (inline) / delete (removes the whole subtree and moves its notes to trash; the hidden root `root` cannot be renamed, moved or deleted, while `root/inbox`, `root/notes` and every other folder are ordinary, fully editable folders) and **folder colors**: 10 preset swatches apply instantly, custom hex (#RGB / #RRGGBB, invalid input shows an inline error), "apply to subfolders" and "clear color"; rendered as a 3px left bar + tinted folder icon (top-level folders tint the icon only, subfolders do not inherit the parent color). Tree header: "title │ refresh │ … collapse all / expand all" (the refresh button spins for 700ms, re-fetches the tree with a shimmer and shows a "目录已刷新" toast)
- [x] `Ctrl+E` toggles **source mode**: edit the raw Markdown in a monospace plain-text pane (with line numbers), then switch back to the Vditor IR view
- [x] Note context menu: duplicate (copy with a ` - 复制` suffix in the same folder) and delete (straight to trash)
- [x] Empty notes are never written to disk (dropped when you switch away)
- [x] Deleted notes go to the trash and stay recoverable for 30 days
- [x] Full-text search (Ctrl/Cmd + K): a centered **split preview palette** (list on the left, rendered note preview on the right) with highlighted keyword matches in titles and body plus a "N matches in body" count; ↑↓ switches the preview, Enter opens; short 2-character queries also return contextual `<mark>` snippets and the total hit count; degrades to a single column at ≤880px
- [x] Toolbar: headings 1–5 and the 8×8 table picker are still menus (hover preview, drag-to-select, size presets), while **the three list buttons (unordered / ordered / task) sit flat in one segmented group** (shared background + hairline dividers; one click inserts, another removes — no submenu; task items render as checkboxes in the editor)
- [x] Image button opens your photo album / file picker and inserts the chosen images directly (always on a new line); pasted screenshots are also saved to `attachments/`
- [x] Dark / light / auto (follow system) themes
- [x] Print button in the top-right corner with a print stylesheet for the current note
- [x] Export menu in the topbar (download arrow next to New): export Markdown (`.md`, downloads the current note as-is, file name = sanitized note title) or PDF (`.pdf`, rendered server-side from the Markdown into an A4 document and downloaded directly, with task-list checkboxes drawn natively — no print dialog; file name = sanitized note title)
- [x] **Import notes**: the top-left import button (or type "导入" in the command palette, or right-click a folder → "导入到此处…") opens a **single-page import dialog** — drop files / folders in (or pick files / a folder). Once selected it only reports "N files · total size": **no file-type breakdown and no parser hints**; rules adapt to whatever you drop. Two option rows are always visible with sensible defaults (name conflict: auto-number `(2)` or skip; keep folder structure — build subfolders from relative paths; keep timestamps). **Target is unambiguous**: the top-left entry imports to the **hidden root `root`** by default (root-level notes are shown in the tree without rendering a `root` row) — dropped folders become folders named after them under `root`, loose files go into a newly created `root/导入` folder; a folder's right-click → "导入到此处…" defaults to that folder (unchecking keep folder structure flattens everything into the target). **On successful upload the dialog closes automatically** (no steps, no success page, no result page); a file capsule flies along an arc into the sidebar import button (2 ghost trails) + pulse + bubble "已转入后台，在这里查看"; **only upload failures stay in the dialog with an error message** and a "重试上传" button. Parsing and importing run in the background: the button becomes "importing in background" (progress ring + breathing arrow) and opens a small panel with percent / phase x/y / target / file count / cancel; completion refreshes the tree and expands the written top-level folders and subfolders, turns the ring green with ✓ and a bubble "导入完成 · 目录已自动刷新", then quietly returns to idle after ~1.9s; clicking the button in the done state opens the panel showing imported count with one-click **undo** (moves notes to trash). Closing the dialog, refreshing (an active job is restored and polled) or going offline does not interrupt it. **Only one background import at a time**: any entry point is rejected while busy (toast + button pulse) and `POST /api/import/jobs` answers `409 import_busy`. Intermediate files are cleaned up when the job ends. Supports OneNote (`.one` / `.onepkg` — full notebook packages create top-level and section folders per package/section name, single-section packages per section; sections and pages keep their original OneNote order in the tree; one note per page, to-do tags become task lists, images go to `attachments/`), Markdown (keeps body, front matter title/tags, relative images) and TXT (UTF-8 / GB18030 auto-detect, blank-line paragraphs, hard line breaks inside paragraphs); mix multiple files and formats, one note per file.
- [x] One container; up and running with a single docker command

## UI map

![UI map: annotated main screen](docs/screenshots/ui-map.png)

On desktop the screen does two things: folders on the left, writing on the right; everything else lives in overlays.

- **1 Sidebar top**: brand, **import button** (plain arrow by default; a progress ring + breathing arrow while importing in the background, a green ✓ when finished — click it to toggle the background job panel) and the settings entry (`Ctrl/Cmd + ,` also opens settings).
- **2 Filter notes**: filters the tree by title and body as you type.
- **3 New note**: created in the selected folder (press `N` when no note is open; while a note is open `N` does nothing so it cannot wipe the current view — the button still works anytime).
- **4 Folder tree**: nested folders collapse (**clicking a row selects it and expands / collapses it**; the caret only toggles and keeps the selection), drag to reorder or move across folders (movement threshold + post-drag click suppression to avoid mis-taps); the `+` on a folder row creates a subfolder in place (use `/` in the input to nest); right-click a folder for new subfolder / rename / delete (notes inside go to trash), folder color (10 swatches / custom hex / apply to subfolders / clear; left color bar + tinted icon, roots tint the icon only) and "导入到此处…" (carries that folder in); tree header "refresh │ … collapse all / expand all"; right-click a note to duplicate or delete.
- **5 Topbar**: `[=]` sidebar toggle · Markdown toolbar (bold, italic, heading 1–5, quote, the segmented unordered / ordered / task list group, code, link, image, table) · save button (Saved / Save / Saving… / Empty) · new, export (Markdown / PDF), print, source mode, move to trash; in the trash view it becomes "Back to notes".
- **6 Meta**: folder (click to open "Move to"), created time, word count.
- **7 Editor**: Vditor IR live render; existing notes open silently locked (same layout, no caret, no keyboard), hovering the body shows a faint "click to edit" hint, clicking unlocks and places the caret, `Esc` / blur locks again; new drafts are editable right away; `Ctrl+E` toggles source mode (plain-text editing, monospace + line numbers).
- **8 Hint bar**: common shortcuts.

At ≤880px the sidebar collapses into a left drawer opened by `[=]`:

| Main screen (clean) | Mobile editor | Mobile sidebar drawer |
| --- | --- | --- |
| <img src="docs/screenshots/main.png" width="440"> | <img src="docs/screenshots/mobile.png" width="170"> | <img src="docs/screenshots/mobile-rail.png" width="170"> |

Overlays and popups:

| Screenshot | Overlay · opened by · contents |
| --- | --- |
| <img src="docs/screenshots/palette.png" width="440"> | **Search & command palette** · `Ctrl/Cmd + K`<br>Centered split view: search input + result list on the left (highlighted title/snippet/path, hit count), rendered note preview on the right (Markdown + keyword highlights + matches-in-body count); with an empty query: 6 recent notes + new note / new folder / import / open trash / open settings / toggle theme, previewing the first recent note; single column on narrow screens |
| <img src="docs/screenshots/settings.png" width="440"> | **Settings** · ⚙ in sidebar or `Ctrl/Cmd + ,`<br>Theme (auto / dark / light), autosave interval (1 / 5 / 10 / 30 min), trash entry with count, About & shortcuts |
| <img src="docs/screenshots/table-menu.png" width="440"> | **Table size menu** · toolbar table button<br>8×8 grid (hover preview, press-and-drag) + presets 2×2 / 3×3 / 4×4 / 6×4 |
| <img src="docs/screenshots/context-menu.png" width="440"> | **Note context menu** · right-click a note in the tree<br>Duplicate (creates a ` - 复制` copy in the same folder), Delete (goes straight to trash, toast offers Undo) |
| <img src="docs/screenshots/trash.png" width="440"> | **Trash view** · Settings → Trash<br>Takes over the main area; notes can be restored within 30 days or deleted permanently (with a second confirmation) |

Other overlays: heading menu (toolbar `H`, levels 1–5 and paragraph), export menu (topbar download arrow: `.md` downloads the raw note, `.pdf` is generated server-side and downloaded directly), move-to-folder (folder button at top of editor, includes new folder…), About & shortcuts (Settings → About & shortcuts), confirm dialog, toast, print view (print button, renders only the current note).

## Quick start

```bash
docker run -d --name zfook -p 8080:8080 \
  -v /path/to/notes:/data \
  -e TZ=Asia/Shanghai \
  zfook:0.2.7
```

Open http://localhost:8080 in a browser.

> Images are published to both GHCR (`ghcr.io/tt22yui/zfook`) and Aliyun ACR
> (`crpi-9sbtevs7seg2xgt4.cn-shanghai.personal.cr.aliyuncs.com/nologin/zfook`).
> If ghcr.io is unreachable from your network, substitute the ACR address (same tags: `latest`, `0.1`, or the full version).

> ⚠️ **There is no login page — anyone can access it by default.** That is fine on a LAN or
> localhost. If you expose it to the public internet, put Basic Auth on a reverse proxy first
> (Caddy `basicauth` / Nginx `auth_basic`); otherwise you are publishing your notes directory.

## Local development

```bash
# Backend (Go module lives in server/)
cd server && go run .          # defaults to :8080, data directory ./data

# Frontend (another terminal; Vite proxies /api and /attachments to :8080)
cd web && npm install && npm run dev
```

Build: `cd web && npm run build` (also syncs the output to `server/web/dist` for `go:embed`).

> A fresh clone has no `server/web/dist`, so `go vet` / `go test` fail with
> `pattern all:web/dist: no matching files found`. Run the frontend build once first
> (CI works around it with a placeholder file).

OneNote import relies on the [one2html](https://github.com/msiemens/one2html) CLI (bundled in the Docker image). When running from source, install it locally or point `ZFOOK_ONE2HTML` at the binary:

```bash
cargo install --locked --no-default-features --features bin,onepkg one2html --version 2.0.1
```

End-to-end acceptance: start the server pointed at a temporary data directory, then run
`cd web && npm run test:e2e` (see the header of `web/tests/e2e.cjs`).

## Data directory

```
/data
├── notes/          every note, stored flat as <snowflake-id>.md
├── dirs.json       folder tree (schema v2, hidden root `root` is the sole top-level container), folder/note order, and trash ownership
├── attachments/    images
├── .trash/         trash (<snowflake-id>.md), purged automatically after 30 days
├── .imports/       import jobs (one <job-id>/ each; only a small job.json survives, purged after 24h)
└── .index.db       FTS5 index; safe to delete and rebuild
```

## Status

**v0.2.7 implemented**: Go backend (`server/`, SQLite FTS5 index) + Vue3 / Vditor IR frontend
(`web/`) + multi-stage `Dockerfile` / `docker-compose.yml`.

> Editor round-trips are normalized by Lute (consecutive blank lines collapsed, tables
> re-flowed, trailing newline added, hard line breaks made with trailing spaces are lost). Leave
> a blank line between paragraphs. Every note's body is a plain Markdown `.md` file; the folder
> tree and custom order live in `dirs.json` (rebuilt from notes on startup if missing or corrupt).
>
> **Folder model (schema v2)**: `dirs.json` has a single top-level container, the hidden root
> `root` (the UI never renders a `root` row; it shows root-level notes and top-level folders).
> `root` cannot be renamed, moved or deleted; the former `inbox` / `notes` are now ordinary
> folders `root/inbox` / `root/notes`. On upgrade, all legacy folders and trash ownership are
> migrated to `root/...` with a one-time backup `dirs.json.pre-root.bak` (never overwritten;
> repeated startups are idempotent). Orphaned notes and trash entries with an invalid original
> folder fall back to the root level, and creating a note in `root` does not auto-create folders.
>
> PDF export goes through `POST /api/export/pdf`: the server lays the Markdown out as an A4
> document (`server/pdf`, with NotoSansSC embedded; images are read from the local
> `attachments/` only) and the browser downloads the `.pdf` directly — no print dialog.
> Emoji in the body are drawn as embedded Twemoji bitmaps (no network access at render time).

## License

[Apache License 2.0](LICENSE)

### Third-party assets

- Noto Sans SC (`server/pdf/fonts/`): SIL Open Font License 1.1, see `server/pdf/fonts/OFL.txt`.
- Twemoji graphics (`server/pdf/emoji/`, used to render emoji inside exported PDFs):
  Copyright 2020 Twitter, Inc and other contributors, graphics licensed under **CC-BY 4.0**,
  see `server/pdf/emoji/LICENSE-GRAPHICS`.
