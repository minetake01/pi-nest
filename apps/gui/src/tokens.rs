//! The spacing, size and measure scale the three screens lay out on.
//!
//! The theme owns colour, radius and type. What it does not own is rhythm: how
//! far a row's text sits from the window edge, how tall an inbox row is, how
//! wide the conversation column may grow. Those used to be numbers scattered
//! through the views, which is why neighbouring gutters did not line up. Every
//! screen now measures itself against these tokens, so one change re-aligns all
//! of them.
//!
//! Rules the tokens encode:
//! - One left edge: every row starts on [`space::GUTTER`] from the panel edge.
//! - Two row rhythms: dense lists ([`size::ROW_LIST`]) and content rows
//!   ([`size::ROW_CONTENT`]). Nothing invents its own height.
//! - The conversation column is a reading measure, not the window width
//!   ([`measure::CHAT_DEFAULT`] within [`measure::CHAT_MIN`]..[`measure::CHAT_MAX`]).

/// The 4pt spacing scale, plus the shared gutter.
pub mod space {
    /// 4 — inside a chip, between a dot and its label.
    pub const XS: f32 = 4.0;
    /// 6 — between rows of one block.
    pub const SM: f32 = 6.0;
    /// 10 — a block's own padding.
    pub const MD: f32 = 10.0;
    /// 16 — between blocks, and the single left edge every row starts on.
    pub const LG: f32 = 16.0;
    /// 24 — between a screen's major regions.
    pub const XL: f32 = 24.0;
    /// The one left edge: panel inset plus row padding lands text here.
    pub const GUTTER: f32 = 16.0;
}

/// Heights and fixed extents.
pub mod size {
    /// A 0.5pt border, the theme's hairline.
    pub const HAIRLINE: f32 = 0.5;
    /// A status dot.
    pub const DOT: f32 = 7.0;
    /// An inbox row: one line of text, so 20 rows fit in 820pt of window.
    pub const ROW_LIST: f32 = 26.0;
    /// A group label row inside the inbox (a project name).
    pub const ROW_GROUP: f32 = 20.0;
    /// A compact content row (a tool call, a verdict under a step).
    pub const ROW_CONTENT: f32 = 22.0;
    /// A screen's title block.
    pub const HEADER: f32 = 46.0;
    /// The tab strip under the title.
    pub const TABS: f32 = 34.0;
    /// The drag rail that resizes the conversation column.
    pub const RAIL: f32 = 5.0;
    /// The status line under the composer.
    pub const STATUS_LINE: f32 = 20.0;
}

/// Widths of the parts that can be resized or must stay readable.
pub mod measure {
    /// The conversation column's usable range and default reading measure.
    pub const CHAT_MIN: f32 = 520.0;
    pub const CHAT_MAX: f32 = 980.0;
    pub const CHAT_DEFAULT: f32 = 760.0;
    /// The trajectory's detail pane and the ops screen's inspector.
    pub const DETAIL_DEFAULT: f32 = 360.0;
}
