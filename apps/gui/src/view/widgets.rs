//! Small pieces every screen shares: status marks, chips, banners, time.
//!
//! They live here so a verdict looks the same in the transcript, in the
//! trajectory and in the ops inspector, and so the impression "it is the same
//! thing" is carried by the code as well as by the data.

use rune::{Color, El, row, spacer, text};
use rune_kit::Kit;

use crate::model::{SteeringEvidence, truncate};
use crate::tokens::{size, space};

/// A status dot, the smallest mark that says "this one is different".
pub fn dot(tint: Color) -> El {
    el_dot(tint)
}

fn el_dot(tint: Color) -> El {
    rune::el()
        .size(size::DOT, size::DOT)
        .radius(size::DOT / 2.0)
        .fill(tint)
}

/// The status chip a session carries in lists and headers.
pub fn status_chip(status: &str, needs_human: bool, k: &Kit) -> El {
    let (label, fill, ink, border) = if needs_human || status == "needs_human" {
        ("要対応", k.c.warning.bg, k.c.warning.fg, k.c.warning.border)
    } else {
        match status {
            "active" => ("実行中", k.c.bg_accent, k.c.text_contrast, k.c.bg_accent),
            "closed" => ("終了", k.c.layer_01, k.c.text_faint, k.c.border_base),
            _ => ("待機", k.c.layer_02, k.c.text_muted, k.c.border_base),
        }
    };
    rune::row()
        .role("status")
        .label(label)
        .h(17.0)
        .px(space::XS + 1.0)
        .center()
        .radius(k.radius.xs)
        .fill(fill)
        .border(size::HAIRLINE, border)
        .child(text(label).font(k.ty.small).color(ink))
}

/// A full-width strip that carries one message for the whole screen.
pub fn banner_row(message: &str, fg: Color, bg: Color, k: &Kit) -> El {
    row()
        .w_full()
        .min_h(28.0)
        .px(space::GUTTER)
        .py(space::XS)
        .center_y()
        .fill(bg)
        .child(text(message).font(k.ty.small).color(fg).grow(1.0))
}

/// The event id as the screens refer to it: short, monospaced, prefixed.
pub fn event_label(event_id: &str) -> String {
    format!("#{}", crate::model::short_id(event_id))
}

/// Evidence chips: one pressable chip per quoted statement.
pub fn evidence_chips(evidence: &[SteeringEvidence], k: &Kit, scope: &str) -> El {
    let mut chips = row().w_full().gap(space::XS).flex_wrap();
    for (index, item) in evidence.iter().enumerate() {
        let event_id = item.event_id.clone();
        let quote = item.quote.clone();
        chips = chips.child(
            row()
                .key(format!("{scope}:evidence:{index}"))
                .h(size::ROW_CONTENT - 2.0)
                .px(space::SM)
                .gap(space::SM)
                .center_y()
                .radius(k.radius.xs)
                .fill(k.c.layer_02)
                .border(size::HAIRLINE, k.c.border_base)
                .child(
                    text(event_label(&event_id))
                        .font(k.ty.mono)
                        .color(k.c.text_muted),
                )
                .child(
                    text(truncate(&quote, 64))
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                )
                .on_press(move |s: &mut crate::app::AppState| {
                    s.open_evidence(event_id.clone(), quote.clone())
                }),
        );
    }
    chips
}

/// A label/value pair for the inspector panes: label left, value right, one line.
pub fn kv(label: &str, value: &str, k: &Kit) -> El {
    row()
        .w_full()
        .gap(space::SM)
        .center_y()
        .child(text(label).font(k.ty.small).color(k.c.text_faint).w(96.0))
        .child(
            text(value)
                .font(k.ty.small)
                .color(k.c.text_base)
                .grow(1.0)
                .truncate(),
        )
}

/// A key/value row whose value is monospace (ids, sequences, hashes).
pub fn kv_mono(label: &str, value: &str, k: &Kit) -> El {
    row()
        .w_full()
        .gap(space::SM)
        .center_y()
        .child(text(label).font(k.ty.small).color(k.c.text_faint).w(96.0))
        .child(
            text(value)
                .font(k.ty.mono)
                .color(k.c.text_base)
                .grow(1.0)
                .truncate(),
        )
}

/// A section label inside a pane.
pub fn pane_title(title: &str, k: &Kit) -> El {
    row()
        .w_full()
        .pb(space::XS)
        .child(text(title).font(k.ty.small_medium).color(k.c.text_muted))
        .child(spacer())
}

pub fn local_time(ts: &str) -> String {
    chrono::DateTime::parse_from_rfc3339(ts)
        .map(|time| {
            time.with_timezone(&chrono::Local)
                .format("%H:%M")
                .to_string()
        })
        .unwrap_or_else(|_| {
            ts.get(11..16)
                .map(str::to_owned)
                .unwrap_or_else(|| "—".to_owned())
        })
}

fn parse_ts(ts: &str) -> Option<chrono::DateTime<chrono::Utc>> {
    chrono::DateTime::parse_from_rfc3339(ts)
        .ok()
        .map(|time| time.with_timezone(&chrono::Utc))
}

/// Whole seconds between two RFC3339 timestamps.
pub fn seconds_between(from: &str, to: &str) -> Option<i64> {
    Some((parse_ts(to)? - parse_ts(from)?).num_seconds())
}

/// "8m12s" — a duration someone reads at a glance.
pub fn short_duration(seconds: i64) -> String {
    let seconds = seconds.max(0);
    if seconds >= 3600 {
        format!("{}h{:02}m", seconds / 3600, (seconds % 3600) / 60)
    } else if seconds >= 60 {
        format!("{}m{:02}s", seconds / 60, seconds % 60)
    } else {
        format!("{seconds}s")
    }
}

/// "12分" — how long ago, in the unit that matters at that distance.
pub fn relative_time(ts: &str, now: f64) -> String {
    let Some(when) = parse_ts(ts) else {
        return "—".to_owned();
    };
    let seconds = (now as i64) - when.timestamp();
    if seconds < 60 {
        "たった今".to_owned()
    } else if seconds < 3600 {
        format!("{}分", seconds / 60)
    } else if seconds < 86_400 {
        format!("{}時間", seconds / 3600)
    } else {
        format!("{}日", seconds / 86_400)
    }
}
