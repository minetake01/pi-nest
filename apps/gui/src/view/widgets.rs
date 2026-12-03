//! Small pieces every screen shares: badges, chips, section labels, key/value
//! grids, quotes, dots and the time arithmetic.
//!
//! They live here so "it is the same thing" is true of the code too: the badge
//! in the health line and the badge in a table cell are one function.

use rune::{Color, El, col, row, text};
use rune_kit::Kit;

use crate::model::{SteeringEvidence, truncate};
use crate::tokens::{color, radius, size, space};

/// What a badge says about itself. The fill carries the meaning, the text the
/// fact.
#[derive(Clone, Copy, PartialEq, Eq)]
pub enum Tone {
    Plain,
    Active,
    Warn,
    Error,
    Ok,
    Observer,
    ObserverFailed,
}

pub fn badge(label: &str, tone: Tone, k: &Kit) -> El {
    let (fill, ink) = match tone {
        Tone::Plain => (k.c.layer_03, k.c.text_muted),
        Tone::Active => (color::active_fill(), color::active_ink()),
        Tone::Warn => (k.c.warning.bg, k.c.warning.fg),
        Tone::Error => (color::failure_fill(), color::failure_ink()),
        Tone::Ok => (k.c.success.bg, k.c.success.fg),
        Tone::Observer => (color::observer_fill(), color::observer_ink()),
        Tone::ObserverFailed => (color::failure_fill(), color::failure_ink()),
    };
    row()
        .role("badge")
        .label(label)
        .h(size::BADGE)
        .px(space::S3 - 2.0)
        .center()
        .radius(radius::R1)
        .fill(fill)
        .child(text(label).font(k.ty.small).color(ink))
}

/// A small badge for the sidebar's 運用 row.
pub fn badge_small(label: &str, tone: Tone, k: &Kit) -> El {
    let (fill, ink) = match tone {
        Tone::Warn => (k.c.warning.bg, k.c.warning.fg),
        _ => (k.c.layer_03, k.c.text_muted),
    };
    row()
        .h(size::BADGE_SM)
        .px(space::S2)
        .center()
        .radius(radius::R1)
        .fill(fill)
        .child(text(label).font(k.ty.small).color(ink))
}

/// The design's search field: one hairline box, the lens inside it, then the
/// field. The field is exactly the box's inner height, so the text and the
/// lens share one centre line whatever the box's height.
pub fn search_field(key: &str, input: rune_kit::TextInput, height: f32, k: &Kit) -> El {
    let inner = height - size::HAIRLINE * 2.0;
    row()
        .h(height)
        .px(space::S3)
        .gap(space::S2)
        .center_y()
        .radius(radius::R1)
        .border(size::HAIRLINE, k.c.border_base)
        .child(rune::icon(&crate::view::icons::SEARCH, 12.0).color(k.c.text_faint))
        .child(
            input
                .plain()
                .width(None)
                .height(inner)
                .build(k)
                .key(key.to_owned())
                .grow(1.0)
                .min_w(0.0),
        )
}

/// A filter chip: a pill, taller when it stands alone in a tool row.
pub fn chip(label: String, on: bool, tall: bool, k: &Kit, key: &str) -> El {
    let height = if tall { size::CHIP_TALL } else { size::CHIP };
    let fill = if on {
        rune::color::hex("#2a3550").expect("chip on")
    } else {
        k.c.layer_03
    };
    let ink = if on {
        rune::color::hex("#cfe0ff").expect("chip on ink")
    } else {
        k.c.text_muted
    };
    row()
        .key(key.to_owned())
        .role("chip")
        .label(label.clone())
        .h(height)
        .px(space::S3)
        .center()
        .radius(radius::PILL)
        .fill(fill)
        .child(text(label).font(k.ty.small).color(ink))
}

/// A section label: what it groups, and how many it groups.
pub fn section(label: &str, count: Option<usize>, tone: Option<Color>, k: &Kit) -> El {
    let mut row_ = row()
        .role("section")
        .label(label.to_owned())
        .w_full()
        .h(size::SEC)
        .px(space::S4)
        .gap(space::S2)
        .center_y()
        .child(
            text(label)
                .font(k.ty.small)
                .color(tone.unwrap_or(k.c.text_faint)),
        );
    if let Some(count) = count {
        row_ = row_.child(
            text(count.to_string())
                .font(k.ty.small)
                .color(k.c.text_muted),
        );
    }
    row_
}

/// One key/value pair. `key_width` is 88 in the trajectory and 96 in ops.
///
/// The value wraps: an inspector is where a value is read whole, so a long
/// one takes more lines instead of being cut at the panel's edge.
pub fn kv(key: &str, value: &str, key_width: f32, mono: bool, k: &Kit) -> El {
    let font = if mono { k.ty.mono } else { k.ty.small };
    kv_el(
        key,
        text(value)
            .font(font.lh(size::KV_LINE))
            .color(k.c.text_base)
            .wrap_anywhere(),
        key_width,
        k,
    )
}

/// A row whose value is made of more than one piece (a model and a timeout, a
/// path and a name).
///
/// The drawing's `.kv` is a grid of 20pt lines (the body's line height): the
/// key sits on the first line, top-aligned, so a value of several lines
/// keeps its key level with its first line, and the key column never gives
/// way to a long value.
pub fn kv_el(key: &str, value: El, key_width: f32, k: &Kit) -> El {
    row()
        .w_full()
        .min_h(size::KV_LINE)
        .items_start()
        .gap(space::S3)
        .child(
            text(key)
                .font(k.ty.small.lh(size::KV_LINE))
                .color(k.c.text_faint)
                .w(key_width)
                .min_w(key_width)
                .truncate(),
        )
        .child(
            row()
                .grow(1.0)
                .min_w(0.0)
                .min_h(size::KV_LINE)
                .center_y()
                .child(value.grow(1.0).min_w(0.0)),
        )
}

/// A quoted statement with where it came from: evidence, or the reply an agent
/// got. `tint` is the left rail's colour, which says who spoke.
pub fn quote(body: &str, source: Option<&str>, tint: Color, fill: Color, k: &Kit) -> El {
    let mut content = col()
        .grow(1.0)
        .gap(space::S1)
        .pl(space::S3)
        .pr(space::S3)
        .py(space::S2)
        .child(
            text(body)
                .font(k.ty.small)
                .color(k.c.text_base)
                .grow(1.0)
                .wrap_anywhere(),
        );
    if let Some(source) = source {
        content = content.child(
            text(source)
                .font(k.ty.small)
                .color(k.c.text_accent)
                .w_full()
                .wrap_anywhere(),
        );
    }
    row()
        .w_full()
        .mb(space::S2)
        .radius(radius::R1)
        .fill(fill)
        .border_sides([0.0, 0.0, 0.0, 2.0], tint)
        .child(content)
}

/// Evidence chips: one chip per quoted statement, each opening the event.
pub fn evidence_chips(evidence: &[SteeringEvidence], k: &Kit, scope: &str) -> El {
    let mut chips = row().w_full().min_w(0.0).gap(space::S2).flex_wrap();
    for (index, item) in evidence.iter().enumerate() {
        let event_id = item.event_id.clone();
        let quote = item.quote.clone();
        chips = chips.child(
            // A chip is never wider than its row: the quote gives way, the
            // event it opens keeps its name.
            row()
                .key(format!("{scope}:evidence:{index}"))
                .h(size::CHIP)
                .px(space::S3)
                .gap(space::S2)
                .center_y()
                .shrink()
                .min_w(0.0)
                .max_w(f32::MAX)
                .radius(radius::PILL)
                .fill(k.c.layer_03)
                .child(
                    text(event_label(&event_id))
                        .font(k.ty.mono)
                        .color(k.c.text_muted),
                )
                .child(
                    text(truncate(&quote, 56))
                        .font(k.ty.small)
                        .color(k.c.text_faint)
                        .shrink()
                        .min_w(0.0)
                        .truncate(),
                )
                .on_press(move |s: &mut crate::app::AppState| {
                    s.open_evidence(event_id.clone(), quote.clone())
                }),
        );
    }
    chips
}

/// A status dot.
pub fn dot(tint: Color) -> El {
    rune::el()
        .size(size::DOT, size::DOT)
        .radius(size::DOT / 2.0)
        .fill(tint)
}

/// A spinner for a session that is running now.
pub fn spinner(k: &Kit) -> El {
    rune::icon(&crate::view::icons::SPIN, 10.0).color(k.c.text_accent)
}

/// The event id as the screens refer to it: short, prefixed.
pub fn event_label(event_id: &str) -> String {
    format!("#{}", crate::model::short_id(event_id))
}

/// "17:23" today, "11/29 17:23" on another day, "2025/11/29 17:23" in another
/// year: the ops screen lists records that outlive the day (and the year) they
/// were made, and a bare hour would lie about them.
pub fn local_time(ts: &str) -> String {
    local_stamp(ts, "%H:%M")
}

/// The same clock, with seconds: an inspector names the exact moment.
pub fn local_date_time(ts: &str) -> String {
    local_stamp(ts, "%H:%M:%S")
}

fn local_stamp(ts: &str, time_format: &str) -> String {
    use chrono::Datelike;
    let Ok(time) = chrono::DateTime::parse_from_rfc3339(ts) else {
        return "—".to_owned();
    };
    let time = time.with_timezone(&chrono::Local);
    if time.date_naive() == chrono::Local::now().date_naive() {
        time.format(time_format).to_string()
    } else if time.year() == chrono::Local::now().year() {
        time.format(&format!("%m/%d {time_format}")).to_string()
    } else {
        time.format(&format!("%Y/%m/%d {time_format}")).to_string()
    }
}

fn parse_ts(ts: &str) -> Option<chrono::DateTime<chrono::Utc>> {
    chrono::DateTime::parse_from_rfc3339(ts)
        .ok()
        .map(|time| time.with_timezone(&chrono::Utc))
}

/// Seconds from `from` to `to`, or None when either is not a timestamp.
pub fn seconds_between(from: &str, to: &str) -> Option<i64> {
    Some((parse_ts(to)? - parse_ts(from)?).num_seconds())
}

/// "8m12s" — a duration read at a glance.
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

/// "0.8s" — a tool call's length: tenths under a minute, where calls live.
pub fn call_duration(seconds: f64) -> String {
    if seconds < 60.0 {
        format!("{seconds:.1}s")
    } else {
        short_duration(seconds as i64)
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

/// "3日" — how long something has been running since `ts`.
pub fn uptime(ts: &str, now: f64) -> String {
    let Some(when) = parse_ts(ts) else {
        return "—".to_owned();
    };
    let seconds = (now as i64) - when.timestamp();
    if seconds < 60 {
        format!("{}秒", seconds.max(0))
    } else if seconds < 3600 {
        format!("{}分", seconds / 60)
    } else if seconds < 86_400 {
        format!("{}時間", seconds / 3600)
    } else {
        format!("{}日", seconds / 86_400)
    }
}

/// The `HH:MM:SS` an inspector shows, dated when it is not today.
pub fn stamp(ts: &str) -> String {
    local_stamp(ts, "%H:%M:%S")
}
/// A full-width strip that carries one message for the whole screen, with
/// the one thing to do about it at its right. A long message wraps; the
/// action stays level with the strip's middle.
pub fn banner_row(message: &str, fg: Color, bg: Color, action: Option<El>, k: &Kit) -> El {
    let mut line = row()
        .w_full()
        .min_h(size::HEAD - 14.0)
        .px(space::S5)
        .py(space::S2)
        .gap(space::S3)
        .center_y()
        .fill(bg)
        .child(
            text(message)
                .font(k.ty.small.lh(size::KV_LINE))
                .color(fg)
                .grow(1.0)
                .min_w(0.0)
                .wrap_anywhere(),
        );
    if let Some(action) = action {
        line = line.child(action);
    }
    line
}

/// A session's state as the badge the design draws for it.
pub fn status_chip(status: &str, needs_human: bool, k: &Kit) -> El {
    if needs_human || status == "needs_human" {
        badge("要対応", Tone::Warn, k)
    } else {
        match status {
            "active" => badge("実行中", Tone::Active, k),
            "closed" => badge("終了", Tone::Plain, k),
            _ => badge("待機", Tone::Plain, k),
        }
    }
}

/// The screen's title bar: the title, then what describes it, then the
/// actions at the far right, clear of the window's caption buttons. Every
/// screen's header is this one, so their titles stand on the same line.
/// The title gives way first and the description after it; the actions never
/// do.
pub fn title_bar(
    key: &str,
    title: El,
    describe: Vec<El>,
    actions: Option<El>,
    caption: f32,
    k: &Kit,
) -> El {
    let mut line = row()
        .key(key.to_owned())
        // With no title bar above, the header is where the window is held.
        .window_drag()
        .w_full()
        .h(size::HEAD)
        .pl(space::S5)
        .pr(space::S5 + caption)
        .gap(space::S3)
        .center_y()
        .fill(k.c.bg_base)
        .child(title.shrink().min_w(0.0));
    for piece in describe {
        line = line.child(piece);
    }
    line = line.child(rune::spacer());
    if let Some(actions) = actions {
        line = line.child(actions);
    }
    line
}

/// A tab strip: the tabs on the strip's own hairline, 16 apart.
pub fn tab_strip(key: &str, tabs: Vec<El>, k: &Kit) -> El {
    row()
        .key(key.to_owned())
        .w_full()
        .h(size::TABS)
        .px(space::S5)
        .gap(space::S5)
        .fill(k.c.bg_base)
        .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k.c.border_base)
        .children(tabs)
}

/// A tab strip's tab, as the design draws it: plain text, the selected one dark
/// with a 2pt accent rule under it, sitting on the strip's own hairline.
pub fn tab(
    label: &str,
    on: bool,
    key: &str,
    on_press: impl Fn(&mut crate::app::AppState, &mut rune::Tx) + 'static,
    k: &Kit,
) -> El {
    col()
        .key(key.to_owned())
        .role("tab")
        .label(label.to_owned())
        .h(size::TABS)
        .justify_end()
        .on_press_tx(on_press)
        .child(
            text(label)
                .font(k.ty.small)
                .color(if on { k.c.text_base } else { k.c.text_muted })
                .pb(space::S2)
                .border_sides([0.0, 0.0, if on { 2.0 } else { 0.0 }, 0.0], k.c.text_accent),
        )
}

/// The choices a judgment offers, as the buttons that put one into the
/// composer. Every screen that shows options (the proxy line, the needs-human
/// card, the banner) draws this same row.
pub fn option_buttons(
    options: &[String],
    key_prefix: &str,
    truncate_to: usize,
    gap: f32,
    k: &Kit,
) -> El {
    use rune_kit::{Button, ButtonVariant};
    let mut buttons = row().w_full().gap(gap).flex_wrap();
    for (index, option) in options.iter().enumerate() {
        let option = option.clone();
        buttons = buttons.child(
            Button::new(truncate(option.as_str(), truncate_to))
                .help(option.clone())
                .variant(ButtonVariant::Outline)
                .on_press(move |s: &mut crate::app::AppState| s.insert_composer_text(&option))
                .build(k)
                .key(format!("{key_prefix}:{index}")),
        );
    }
    buttons
}
