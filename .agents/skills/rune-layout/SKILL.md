---
name: rune-layout
description: Use when changing or reviewing the PiNest GUI's layout (apps/gui, Rust/Rune), or when a screen overlaps, cuts, misaligns or overflows. Rune's layout rules that differ from CSS intuition, and how to verify a layout.
---

# Rune layout in apps/gui

Rune is flexbox (taffy). Its source is the pinned checkout in `~/.cargo/git/checkouts/rune-*/<rev>/crates`; read it instead of guessing an API.

## Rules that break layouts

- Every element starts at `flex-shrink: 0` (unlike CSS), with `min-width: auto`. Nothing gives way unless told: whatever may give way needs `.shrink().min_w(0.0)` (`.truncate()` sets both). One unshrinkable child pushes its whole row out of the window; that, not a wrong number, is the usual cause of overlap, cut text and overflow.
- Therefore `.w(x)` is rigid. For "this wide when there is room" use `.w(x).shrink().min_w(floor)` or `.grow(1.0).max_w(x)`.
- `.grow(n)` is `flex: n 1 0`. A row of `grow(weight)` cells fills its width in those proportions; `w_frac` does not fill.
- Padding on a `.scroll()` viewport is lost at the scrolled end. Put the inset on the content inside it.
- `.scroll_x()` sizes its content to `max-content` and at least 100% of the viewport, and drops a `min_w` you set on that content; state a floor with a fixed-width strut child. The viewport itself needs `.min_w(0.0)` or it grows to its content.
- `rune_kit::Menu::build` wraps the trigger in an anchor element; that wrapper is what the parent lays out, so shrink it, not the trigger. Menu, Dialog and Combobox surfaces fit the window and scroll; inline lists inside a box do not.
- A menu is as wide as its widest row: bound row text before building it.
- `Button` labels never shrink or truncate; cut the string.
- `TextInput` is 28pt tall and 280pt wide by default (`.height`, `.width(None)`).
- One-line places need one-line strings: fold `split_whitespace` before `.truncate()`.

## Verify

- `cargo test --test layout` renders every scene and pressed-open menu at 980×640, 1440×900 and 2200×1300 and fails on overlap, cut text, overflow, off-centre strips and overlays outside the window. Add a scene (`src/fixtures.rs`, `src/main.rs`) or a `PRESSES` entry for any new state; put long strings in `stress`.
- `pwsh -File scripts/verify-layout.ps1` checks the design's landmark positions.
- Look at the render too: `target/debug/pinest-gui.exe --scene <name> --size WxH --scale 2 --snap a.png --tree a.json --settle`; `--script s.json --at T` replays `[{"t":0.3,"type":"click","key":"<element key>"}]` or `{"type":"wheel","x":..,"y":..,"dy":..}`. The tree's `elements[].rect` is the measured truth.
