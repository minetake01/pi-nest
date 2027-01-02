# Pod Harness desktop (Tauri + SolidJS)

The Tauri shell hosts the Hub client and the window; the UI is SolidJS 2.
The Rust side owns the window, the tray, and two children it runs from the
`pod-harness-node` program: the link, which holds this GUI's key and speaks with the
Hub and with the nodes, and the node of this PC.

## Run

```sh
pnpm install
pnpm --dir apps/desktop dev      # Vite on http://localhost:1420
cargo run --manifest-path apps/desktop/src-tauri/Cargo.toml
```

or `pnpm --dir apps/desktop tauri dev` from the repository root after
`pnpm install`.

The window asks where the Hub is and how to be registered with it, once. The
repository README lists what each screen does. A function has one place: the
title bar names a session, the composer sets what it runs with, and the
settings dialog holds what outlives a session.

- `src/hub.ts` — the Hub calls and the types the screens share.
- `src/notify.ts` — what a fresh read of the lists adds: a new approval request,
  or a session that stopped running, and when to tell it again. The Rust side
  shows it as a system notification unless the window is in front on that very
  session and someone is there.
- `src/App.tsx` — the window: what is connected, what is open, and what is sent.
- `src/lists.ts` — the nodes, sessions, projects and approval requests, read anew
  whenever a change is announced.
- `src/openedSession.ts`, `src/runConfig.ts` — the open session: its record with
  what arrives, and the model it runs with.
- `src/Sidebar.tsx` — the sessions and the search over them.
- `src/NewSession.tsx` — the start of a session: on which node and in which folder.
- `src/SessionTitle.tsx`, `src/SessionLog.tsx`, `src/PermissionCard.tsx` — the parts
  of a session around its transcript.
- `src/task.ts` — one place on a page where work says that it runs, failed or
  finished.
- `src/Connect.tsx`, `src/BackupCodes.tsx` — the Hub's address, and the ways to be
  registered: setup code, another GUI, backup code.
- `src/ProjectDialog.tsx`, `src/SessionDialog.tsx` — a project's name and its folder
  on each node; a session's name, facts and archive.
- `src/FolderDialog.tsx` — picks a folder on another PC; this PC's folders
  use the system's own picker.
- `src/Composer.tsx`, `src/Transcript.tsx` — what is written, and what was said and
  done.
- `src/SessionMemory.tsx`, `src/MemoryPage.tsx`, `src/MemoryRow.tsx` — what a session
  had to do with memory, all memories, and one of them on either page.
- `src/activity.ts`, `src/SessionStats.tsx` — the speed, tokens and cost of a
  session.
- `src/Stat.tsx` — a fact under the composer with the panel it opens.
- `src/format.ts` — how numbers, times and failures read on every screen.
- `src/drafts.ts` — what was typed for a session and not sent yet. Each session
  keeps its own, including the session that is not created yet; closing the app
  lets them go.
- `src/contextUsage.ts`, `src/ContextStat.tsx` — how full the context of a session
  is, as its node measures it.
- `src/VoiceInput.tsx`, `src/recorder.ts` — the microphone of the composer. The
  recording goes to a node, which turns it into text.
- `src/Markdown.tsx` — an agent's answer. It shows no HTML; web links open in the
  system browser. An image is shown only from the session's history, never from
  the web.
- `src/Thumbnail.tsx` — an image that is or was attached, or that a tool returned.
- `src/ImageViewer.tsx` — the image that was pressed, in an answer or a thumbnail,
  over the whole page.
- `src/CopyButton.tsx` — copies an answer or one code block of it.
- `src/settings/` — one file per settings page. `Installation.tsx` shows how far the
  installation of a program is, for the pages that have one.

The local node is the one installed beside the app, or, in a development build,
the one in `backend/bin/`; `POD_HARNESS_NODE_BIN` names another. It starts when the
window connects to a Hub: the link registers its key, under the computer name,
and hands it the device log. `--no-node` or `POD_HARNESS_NO_NODE` starts the app
without it. Its output is in `node.log` in the app's log folder.

The link connects to every node, directly or by a tunnel through the Hub, and
asks each for what it keeps. The Hub is asked for the rest. So the window works
while the Hub is away; the sidebar then says so, and the nodes bring their
records to the Hub later. This PC's node says where it listens in
`endpoint.json` in its state folder. The Hub tells where the others are, and the
link remembers that in `node-addresses.json` beside its key.

Closing the window hides it in the tray and leaves the node running; the tray
menu quits both. A second launch shows the window of the first. A development
build has an identifier of its own, so it runs beside an installed Pod Harness.
A new approval request or the end of a turn is shown as a system notification
unless the window is in front on that session and was used in the last ten
minutes. It is shown again every five minutes, whatever is in front, until
someone uses the window, the request is answered or the session works again. A
click on a notification brings the window back and opens that session.

No screen asks the user to manage the node. If it stops by itself, a banner says
why and offers to start it again. PCs are named only when there is more than
this one.

The model, subscription and memory pages also manage the Hub's own model
access, which only the Memory Runner uses.

On Windows the node and the sidecar it started belong to a job that ends with
the app, even when the app is killed.

## Design

The window has no system frame: `src/WindowBar.tsx` draws the top edge, which
drags the window and holds minimize, maximize and close. The sidebar and that
edge are one frame, and the page is a rounded sheet laid on it.

`src/design/` holds the design:

- `tokens.css` — palette, type scale (Inter 14/22 for the UI, 15/26 for the
  conversation, IBM Plex Mono 13/20, with Noto Sans JP for Japanese), the
  4/6/10/14/20/32 spacing ladder, metrics, radii and motion. A radius follows
  the height of what it rounds, about 0.3 of a control, and a row inside a
  rounded panel takes a smaller one than the panel.
- `components.tsx` / `components.css` — badges, section labels, key/value
  grids, quotes, dots, the spinner, buttons, the search field, choices,
  checkboxes, the title bar, tabs, banners, form rows and the dialog.
- `icons.tsx` — every icon as an SVG path that takes the text colour. No icon
  is a character in a label.

Motion follows <https://aiforui.dev/skills>: a press answers, a disclosure
turns, and the dialog, a banner and an approval request ease in. All of it uses
`--ease-out`. What is used all day (lists, tabs, hovers, choices, the command
menu) does not move, and the reduced-motion setting leaves only the fades.

The window is also used by touch. Nothing scrolls the page as a whole, and the root's
`overscroll-behavior` keeps a finger from pulling it along. What otherwise
shows only under a pointer always shows on a PC with a touch screen.
`design/modal.ts` puts the page behind a dialog out of reach, but not the window's
own bar.

The fonts are bundled under `src/assets/fonts/` with their licences
(Inter and Noto Sans JP: OFL; IBM Plex Mono: OFL). A view takes its
colours and sizes from the tokens rather than writing its own.

## Boundaries

- This GUI's key never reaches the webview or the Rust side. The link
  (`backend/internal/guilink`) signs instructions and checks what nodes answered,
  what they ask approval for, and who signed the definitions.
- The frontend reaches the Hub and the nodes only through `connect` and `link_call`.
- The content security policy in `tauri.conf.json` lets the window run only its own
  scripts and connect only to the Rust side. `blob:` is there for the recorder's worklet.
- An API key typed for a node is sealed for that node, which stores it. The Hub
  keeps the keys typed for itself. No screen can read one
  back.
- Model references (`backend:provider/model`) are displayed as the Hub
  sends them; the GUI never calls a provider directly.
