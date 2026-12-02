//! The marks the design draws, as SVG paths.
//!
//! They are vector icons instead of font characters: the bundled families have
//! no ▸ ▾ ◫ ⌕ or ⚙, and a missing glyph in a UI mark is a hole where a shape
//! should be. Each icon below is the path the design implies, in a 16-point box,
//! drawn with `currentColor` so it takes the ink of where it sits.

use rune::Icon;

/// ▾ — a section or turn that is open.
pub static TRIANGLE_DOWN: Icon = Icon {
    name: "pinest-triangle-down",
    view: 16.0,
    body: r#"<path d="M4.5 6.25H11.5L8 10.5Z" fill="currentColor"/>"#,
};

/// ▸ — a section or turn that is closed, and the step marker of a tool call.
pub static TRIANGLE_RIGHT: Icon = Icon {
    name: "pinest-triangle-right",
    view: 16.0,
    body: r#"<path d="M6.25 4.5V11.5L10.5 8Z" fill="currentColor"/>"#,
};

/// ◫ — the 運用 mark: a panel with a rail, because the screen is about the
/// installation rather than the conversation.
pub static PANEL: Icon = Icon {
    name: "pinest-panel",
    view: 16.0,
    body: r#"<rect x="2.4" y="3.4" width="11.2" height="9.2" rx="1.6" fill="none" stroke="currentColor" stroke-width="1.2"/><path d="M6.2 3.7V12.3" stroke="currentColor" stroke-width="1.2"/>"#,
};

/// ⌕ — search.
pub static SEARCH: Icon = Icon {
    name: "pinest-search",
    view: 16.0,
    body: r#"<circle cx="7" cy="7" r="4.1" fill="none" stroke="currentColor" stroke-width="1.3"/><path d="M10.3 10.3L13.4 13.4" stroke="currentColor" stroke-width="1.3" stroke-linecap="round"/>"#,
};

/// ⚙ — settings, drawn as a hub with eight teeth.
pub static GEAR: Icon = Icon {
    name: "pinest-gear",
    view: 16.0,
    body: r#"<circle cx="8" cy="8" r="2.1" fill="none" stroke="currentColor" stroke-width="1.2"/><circle cx="8" cy="8" r="4.5" fill="none" stroke="currentColor" stroke-width="2" stroke-dasharray="1.25 1.9"/>"#,
};

/// ↑ — send, and the up arrow inside the round send button.
pub static ARROW_UP: Icon = Icon {
    name: "pinest-arrow-up",
    view: 16.0,
    body: r#"<path d="M8 12.6V4.2M4.6 7.5L8 4.1L11.4 7.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round" stroke-linejoin="round"/>"#,
};

/// The running mark: the drawing's `.spin`, a 10pt ring with a 2pt stroke and
/// its right quarter open. In a 10-unit box so the stroke stays 2.
pub static SPIN: Icon = Icon {
    name: "pinest-spin",
    view: 10.0,
    body: r#"<path d="M7.83 2.17A4 4 0 1 0 7.83 7.83" fill="none" stroke="currentColor" stroke-width="2"/>"#,
};

/// → — a link to another screen.
pub static ARROW_RIGHT: Icon = Icon {
    name: "pinest-arrow-right",
    view: 16.0,
    body: r#"<path d="M3.6 8H12.2M9 4.8L12.4 8L9 11.2" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"/>"#,
};

/// + — start a new session in a project.
pub static PLUS: Icon = Icon {
    name: "pinest-plus",
    view: 16.0,
    body: r#"<path d="M8 3.5V12.5M3.5 8H12.5" fill="none" stroke="currentColor" stroke-width="1.5" stroke-linecap="round"/>"#,
};

/// A folder mark for the project picker above the composer.
pub static FOLDER: Icon = Icon {
    name: "pinest-folder",
    view: 16.0,
    body: r#"<path d="M2.4 4.8C2.4 4.03 3.03 3.4 3.8 3.4H6.5L7.8 4.8H12.2C12.97 4.8 13.6 5.43 13.6 6.2V11.2C13.6 11.97 12.97 12.6 12.2 12.6H3.8C3.03 12.6 2.4 11.97 2.4 11.2V4.8Z" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linejoin="round"/>"#,
};

/// A small downward chevron on menu triggers.
pub static CHEVRON_DOWN: Icon = Icon {
    name: "pinest-chevron-down",
    view: 16.0,
    body: r#"<path d="M4.5 6.4L8 9.9L11.5 6.4" fill="none" stroke="currentColor" stroke-width="1.4" stroke-linecap="round" stroke-linejoin="round"/>"#,
};

/// A microphone, for the composer's voice input.
pub static MIC: Icon = Icon {
    name: "pinest-mic",
    view: 16.0,
    body: r#"<rect x="6" y="2.4" width="4" height="7" rx="2" fill="none" stroke="currentColor" stroke-width="1.2"/><path d="M4 7.4a4 4 0 0 0 8 0M8 11.6v2M5.8 13.6h4.4" fill="none" stroke="currentColor" stroke-width="1.2" stroke-linecap="round"/>
"#,
};

/// A paperclip, for attaching a file to the next prompt.
pub static PAPERCLIP: Icon = Icon {
    name: "pinest-paperclip",
    view: 16.0,
    body: r#"<path d="M10.6 4.1L5.2 9.5C4.1 10.6 4.1 12.3 5.2 13.4C6.3 14.5 8 14.5 9.1 13.4L13.3 9.2C14.1 8.4 14.1 7.1 13.3 6.3C12.5 5.5 11.2 5.5 10.4 6.3L6.8 9.9C6.45 10.25 6.45 10.8 6.8 11.15C7.15 11.5 7.7 11.5 8.05 11.15L11 8.2" fill="none" stroke="currentColor" stroke-width="1.25" stroke-linecap="round" stroke-linejoin="round"/>"#,
};
