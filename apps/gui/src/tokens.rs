//! The metrics the three screens are laid out on.
//!
//! These are the numbers the design was drawn with, so a row that is 28 points
//! here is the same row in the drawing. The theme still owns colour, type and
//! radius; this module owns spacing, heights and measures, and every screen
//! measures itself against it instead of inventing a number.
//!
//! Rules the tokens encode:
//! - One 2 / 4 / 8 / 12 / 16 / 24 spacing ladder.
//! - Dense lists are 28 points tall ([`size::ROW`]); content rows are 26
//!   ([`size::E`]) and a turn header is 30 ([`size::TURN`]).
//! - The sidebar is 272 wide, the conversation column 760, the trajectory's
//!   inspector 380 and the ops inspector 400.

/// The spacing ladder.
pub mod space {
    pub const S1: f32 = 2.0;
    pub const S2: f32 = 4.0;
    pub const S3: f32 = 8.0;
    pub const S4: f32 = 12.0;
    pub const S5: f32 = 16.0;
}

/// Corner radii the design uses directly (the theme's own scale is separate).
pub mod radius {
    pub const R1: f32 = 3.0;
    pub const R2: f32 = 6.0;
    /// A pill: half its height.
    pub const PILL: f32 = 10.0;
}

/// Heights, widths and fixed extents.
pub mod size {
    pub const HAIRLINE: f32 = 1.0;
    pub const DOT: f32 = 7.0;
    /// A session row in the inbox.
    pub const ROW: f32 = 28.0;
    /// A table header row (`th`).
    pub const TH: f32 = 24.0;
    /// One line of a key/value grid: the body's 20pt line height.
    pub const KV_LINE: f32 = 20.0;
    /// The indented row under a project.
    pub const SUB_INDENT: f32 = 28.0;
    /// A section label ("要対応 1").
    pub const SEC: f32 = 26.0;
    /// The brand row at the top of the sidebar.
    pub const BRAND: f32 = 44.0;
    /// A filter chip and a lens chip.
    pub const CHIP: f32 = 20.0;
    pub const CHIP_TALL: f32 = 22.0;
    /// The sidebar's footer.
    pub const FOOT: f32 = 30.0;
    /// The screen's title bar.
    pub const HEAD: f32 = 44.0;
    /// The tab strip.
    pub const TABS: f32 = 30.0;
    /// The trajectory's health line and lens row.
    pub const HEALTH: f32 = 34.0;
    /// One lane of the time ribbon.
    pub const LANE: f32 = 16.0;
    pub const AXIS: f32 = 14.0;
    /// A turn header.
    pub const TURN: f32 = 30.0;
    /// An event row in the trajectory.
    pub const E: f32 = 26.0;
    /// A folded run of steps.
    pub const FOLD: f32 = 24.0;
    /// A compaction or branch boundary row in the trajectory.
    pub const BOUNDARY: f32 = 24.0;
    /// A badge, and the small one on the 運用 row.
    pub const BADGE: f32 = 18.0;
    pub const BADGE_SM: f32 = 16.0;
}

/// The widths the screens keep fixed.
pub mod measure {
    pub const SIDEBAR: f32 = 272.0;
    pub const SIDEBAR_MIN: f32 = 200.0;
    pub const SIDEBAR_MAX: f32 = 480.0;
    pub const CHAT: f32 = 760.0;
    pub const CHAT_MIN: f32 = 520.0;
    pub const CHAT_MAX: f32 = 980.0;
    /// The drag rail sits this far outside the conversation column.
    pub const GRIP_OFFSET: f32 = 16.0;
    pub const GRIP: f32 = 6.0;
    pub const GRIP_BAR: f32 = 2.0;
    pub const GRIP_BAR_LEN: f32 = 36.0;
    pub const TRAJ_DETAIL: f32 = 380.0;
    /// A compaction line keeps room for its rule even in a narrow window.
    pub const TRAJ_BOUNDARY_TEXT: f32 = 520.0;
    pub const OPS_DETAIL: f32 = 400.0;
    /// The narrowest an inspector gets when the window is too narrow for
    /// both it and the list at their drawn widths: a key column and a value
    /// of about twenty characters.
    pub const DETAIL_MIN: f32 = 300.0;
    pub const TRAJ_SEARCH: f32 = 200.0;
    /// The widest a lane track gets (a 2560pt window less the sidebar, the
    /// label column and the padding), which bounds the observer lane's bars.
    pub const LANE_TRACK_MAX: f32 = 2200.0;
    /// The lane labels' column in the ribbon.
    pub const LANE_LABEL: f32 = 92.0;
    /// The "who" column of a trajectory row.
    pub const WHO: f32 = 64.0;
    /// A kv grid's key column.
    pub const KV_KEY: f32 = 88.0;
    pub const KV_KEY_OPS: f32 = 96.0;
}

/// Colours the theme has no word for: the observer's purple and the guard's red
/// are roles of their own, not the accent and the danger colour borrowed.
pub mod color {
    use rune::Color;

    fn hex(value: &str) -> Color {
        rune::color::hex(value).expect("valid design colour")
    }

    pub fn observer() -> Color {
        hex("#a07ee8")
    }

    pub fn observer_ink() -> Color {
        hex("#c3a9f5")
    }

    pub fn observer_fill() -> Color {
        hex("#2a2140")
    }

    pub fn failure_ink() -> Color {
        hex("#ff8a83")
    }

    pub fn failure_fill() -> Color {
        hex("#3a1a18")
    }

    pub fn failure_text() -> Color {
        hex("#ff9d96")
    }

    pub fn guard_fill() -> Color {
        hex("#1e1414")
    }

    pub fn active_fill() -> Color {
        hex("#1c2c4a")
    }

    pub fn active_ink() -> Color {
        hex("#9cc0ff")
    }

    pub fn lane_agent() -> Color {
        hex("#4a6fb3")
    }

    pub fn lane_observer() -> Color {
        hex("#3d3a48")
    }

    pub fn lane_observer_failed() -> Color {
        hex("#6b5524")
    }
}
