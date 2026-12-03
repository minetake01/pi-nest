//! The trajectory, as the design draws it: a health line, a lens row, a time
//! ribbon of five lanes, then the record by turn with an inspector beside it.
//!
//! The chat answers "what was said". This answers "what happened, and who
//! decided it": a turn header carries its question, duration, tool count and
//! tokens; every step is one 26-point row; a verdict sits indented under the
//! step it judged. When every judgment fails for the same reason, that is one
//! problem and it is said once, above the list, with a way to the ops screen
//! that measures it.

use std::rc::Rc;

use rune::{Color, El, ScrollSpec, col, el, row, spacer, text};
use rune_kit::{Kit, TextInput};

use crate::app::{AppState, Lens};
use crate::model::{GuardInfo, ItemKind, ProxyInfo, SessionData, tool_summary, truncate};
use crate::tokens::{color, measure, radius, size, space};
use crate::view::icons;
use crate::view::widgets::{Tone, badge, chip, evidence_chips, kv, kv_el, quote, short_duration};

/// One row of the trajectory.
#[derive(Clone, Copy, Debug)]
pub enum TrajRow {
    /// A turn's header: question, duration, tools, tokens.
    Turn(u32),
    /// A transcript item (a step, a message, a verdict, a system event).
    Item(usize),
    /// A run of plain tool calls.
    Fold { first: usize, count: usize },
    /// A compaction or branch boundary.
    Boundary(usize),
    /// The lens kept nothing.
    Empty,
}

#[derive(Clone, Debug, Default)]
pub struct TurnSummary {
    pub turn: u32,
    pub question: String,
    pub started_at: String,
    pub duration: i64,
    pub steps: u64,
    pub tokens: u64,
    pub cost: String,
}

pub fn body(state: &AppState, k: &Kit) -> El {
    let Some(data) = state.selected_data() else {
        return col().w_full().grow(1.0).min_h(0.0).center().child(
            text("セッションを選択してください")
                .font(k.ty.body)
                .color(k.c.text_muted),
        );
    };
    let rows = Rc::new(build_rows(data, state));
    let turns = Rc::new(build_turns(data));
    let clock = Rc::new(data.working_clock());
    let version = data.structure_version ^ (state.lens as u64);
    let key_rows = rows.clone();
    let build_rows_ = rows.clone();
    let build_turns = turns.clone();
    let list = col()
        .key("traj-list")
        .w_full()
        .grow(1.0)
        .min_w(0.0)
        .min_h(0.0)
        .scroll(ScrollSpec::default())
        .child(
            col()
                .key("traj-rows")
                .w_full()
                .growth(rune::GrowthSpec::default())
                .virtual_rows(
                    rows.len(),
                    size::E,
                    move |state: &AppState, index| state.traj_key(&key_rows, index).into(),
                    // A trajectory row is a record, whole when it appears.
                    move |state: &AppState, index| {
                        render_row(state, &build_rows_, &build_turns, &clock, index).arrives_whole()
                    },
                )
                .virtual_rows_version(version),
        );
    let mut split = col().w_full().grow(1.0).min_h(0.0);
    if let Some(alert) = systematic_alert(state, data, k) {
        split = split.child(alert);
    }
    col()
        .key("trajectory")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .child(health(state, data, k))
        .child(lens_row(state, data, k))
        .child(row().w_full().px(space::S5).child(lanes(state, data, k)))
        .child(
            split.child(
                row()
                    .w_full()
                    .grow(1.0)
                    .min_h(0.0)
                    // The drawing's `.split { margin-top: 8px }`.
                    .mt(space::S3)
                    // The border is outside the content, as order-top is.
                    .pt(size::HAIRLINE)
                    .border_sides([size::HAIRLINE, 0.0, 0.0, 0.0], k.c.border_base)
                    .child(list)
                    .child(inspector(state, data, &rows, k)),
            ),
        )
}

/// The health line: what the session did, in the numbers the record holds.
fn health(state: &AppState, data: &SessionData, k: &Kit) -> El {
    let stats = data.stats();
    let turns = stats.usage.turns.max(data.turn as u64);
    // The facts wrap onto a second line in a narrow window; the totals at the
    // right stay on the first, at the strip's right edge.
    let mut line = row()
        .grow(1.0)
        .min_w(0.0)
        .gaps(space::S2, space::S3)
        .center_y()
        .flex_wrap()
        .child(fact(&format!("{turns} ターン"), k))
        .child(sep(k))
        .child(fact(&format!("{} ツール", stats.steps), k))
        .child(
            text(format!("(エラー {})", stats.tool_errors))
                .font(k.ty.small)
                .color(k.c.text_faint),
        )
        .child(sep(k))
        .child(fact(
            &format!("observer 判定 {}", stats.observer_judgments),
            k,
        ));
    if stats.observer_failures > 0 {
        let label = if systematic(state, data).is_some() {
            "失敗率 100% · 同一原因".to_owned()
        } else {
            format!("失敗 {}", stats.observer_failures)
        };
        line = line.child(badge(&label, Tone::Warn, k));
    }
    line = line
        .child(sep(k))
        .child(fact(&format!("steer {}", stats.steers), k))
        .child(sep(k))
        .child(fact("guard", k));
    if stats.guard_blocks > 0 {
        line = line.child(badge(
            &format!("停止 {}", stats.guard_blocks),
            Tone::Error,
            k,
        ));
    }
    line = line
        .child(sep(k))
        .child(fact(&format!("compaction {}", stats.compactions), k))
        .child(sep(k))
        .child(fact(&format!("gen {}", stats.generation), k));
    row()
        .key("traj-health")
        .w_full()
        .min_h(size::HEALTH)
        .px(space::S5)
        .py(space::S2)
        .gap(space::S4)
        .center_y()
        .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k.c.border_base)
        .child(line)
        .child(
            text(format!(
                "{} tok · {} · {}",
                stats.usage.short_tokens(),
                stats.usage.cost(),
                relative_span(data)
            ))
            .font(k.ty.small)
            .color(k.c.text_muted),
        )
}

/// How long the session has worked, as the ribbon counts it.
fn relative_span(data: &SessionData) -> String {
    match data.working_clock().last() {
        Some(seconds) => short_duration(seconds.round() as i64),
        None => "—".to_owned(),
    }
}

fn fact(text_: &str, k: &Kit) -> El {
    // The drawing's .health is 12pt in the body ink: these are the numbers.
    text(text_).font(k.ty.small).color(k.c.text_base)
}

fn sep(k: &Kit) -> El {
    text("·").font(k.ty.small).color(k.c.text_faint)
}

/// The lens row: how many rows each lens would keep, and what to do with the
/// individual silent judgments.
fn lens_row(state: &AppState, data: &SessionData, k: &Kit) -> El {
    let mut line = row()
        .key("traj-lens")
        .w_full()
        .h(size::HEALTH)
        .px(space::S5)
        .gap(space::S2)
        .center_y();
    for lens in [Lens::Abnormal, Lens::Intervene, Lens::Context, Lens::All] {
        let count = lens_count(data, lens);
        let on = state.lens == lens;
        let label = format!("{} {}", lens.title(), count);
        let chip_el = chip(label, on, true, k, &format!("lens:{}", lens.title()))
            .on_press_tx(move |s: &mut AppState, tx| s.set_lens(lens, tx));
        line = line.child(chip_el);
    }
    // The drawing's `.lens .right`: a small checkbox line and a 200×22 search
    // field with the lens inside it, 16pt apart.
    let on = state.show_silent;
    let check = row()
        .key("traj-silent")
        .role("checkbox")
        .label("個々の silent 判定を表示")
        .gap(space::S2)
        .center_y()
        .hit()
        .on_press_tx(|s: &mut AppState, tx| {
            let next = !s.show_silent;
            s.set_show_silent(next, tx);
        })
        .child(
            row()
                .w(11.0)
                .h(11.0)
                .min_w(11.0)
                .center()
                .radius(2.0)
                .border(size::HAIRLINE, k.c.text_muted)
                .child(if on {
                    el().w(5.0).h(5.0).radius(1.0).fill(k.c.text_base)
                } else {
                    el().w(0.0).h(0.0)
                }),
        )
        .child(
            text("個々の silent 判定を表示")
                .font(k.ty.small)
                .color(k.c.text_muted)
                .shrink()
                .min_w(0.0)
                .truncate(),
        );
    // The search gives way before the chips do, down to a field that still
    // shows its lens and a few characters.
    let search = crate::view::widgets::search_field(
        "traj-search",
        TextInput::new(&state.traj_query)
            .placeholder("軌跡を検索")
            .on_edit(|s: &mut AppState| &mut s.traj_query),
        22.0,
        k,
    )
    .w(measure::TRAJ_SEARCH)
    .shrink()
    .min_w(TRAJ_SEARCH_MIN);
    line.child(spacer())
        .child(check.shrink().min_w(0.0))
        .child(search.ml(space::S4 - space::S2))
}

/// The narrowest the trajectory's search gets in a narrow window.
const TRAJ_SEARCH_MIN: f32 = 96.0;

fn lens_count(data: &SessionData, lens: Lens) -> usize {
    data.items
        .iter()
        .filter(|item| visible(&item.kind, lens))
        .count()
}

/// The time ribbon: one 16-point lane per actor, with a segment where it was
/// busy and a tick where it spoke.
fn lanes(state: &AppState, data: &SessionData, k: &Kit) -> El {
    let clock = Clock::of(data);
    let mut wrap = col()
        .key("traj-lanes")
        .w_full()
        // `.lane-wrap` pads 4 inside a 1pt border the box does not include.
        .py(space::S2 + size::HAIRLINE)
        .radius(radius::R1)
        .border(size::HAIRLINE, k.c.border_base)
        .fill(k.c.bg_base);
    wrap = wrap.child(lane(
        "人間",
        ticks(data, &clock, |kind| matches!(kind, ItemKind::User { .. })),
        k.c.text_base,
        false,
        k,
    ));
    wrap = wrap.child(lane(
        "エージェント",
        turn_spans(data, &clock),
        color::lane_agent(),
        false,
        k,
    ));
    let observer_failed = systematic(state, data).is_some();
    wrap = wrap.child(lane(
        "observer",
        turn_spans_by(data, &clock, |kind| matches!(kind, ItemKind::Proxy { .. })),
        if observer_failed {
            color::lane_observer_failed()
        } else {
            color::lane_observer()
        },
        true,
        k,
    ));
    wrap = wrap.child(lane(
        "guard",
        ticks(data, &clock, |kind| matches!(kind, ItemKind::Guard { .. })),
        k.c.danger.fg,
        false,
        k,
    ));
    wrap = wrap.child(lane(
        "ハーネス",
        ticks(data, &clock, |kind| matches!(kind, ItemKind::System { .. })),
        k.c.warning.fg,
        false,
        k,
    ));
    wrap.child(axis(&clock, k))
}

#[derive(Clone, Copy, Debug)]
struct Span {
    start: f32,
    len: f32,
}

/// The ribbon's scale: each item's place on the working clock, and the
/// clock's length. The ribbon runs over working time, so a session resumed
/// days later still fits its width.
struct Clock {
    at: Vec<f64>,
    len: f64,
}

impl Clock {
    fn of(data: &SessionData) -> Clock {
        let at = data.working_clock();
        let len = at.last().copied().unwrap_or(0.0).max(1.0);
        Clock { at, len }
    }

    fn fraction(&self, index: usize) -> Option<f32> {
        self.at
            .get(index)
            .map(|seconds| (seconds / self.len).clamp(0.0, 1.0) as f32)
    }
}

/// The least share of the track a mark takes, so an instant still shows.
const MARK_MIN: f32 = 0.004;

fn ticks(data: &SessionData, clock: &Clock, pick: impl Fn(&ItemKind) -> bool) -> Vec<Span> {
    data.items
        .iter()
        .enumerate()
        .filter(|(_, item)| pick(&item.kind))
        .filter_map(|(index, _)| clock.fraction(index))
        .map(|start| Span {
            start,
            len: MARK_MIN,
        })
        .collect()
}

/// A turn is a span: from its first recorded row to its last.
fn turn_spans(data: &SessionData, clock: &Clock) -> Vec<Span> {
    turn_spans_by(data, clock, |_| true)
}

fn turn_spans_by(data: &SessionData, clock: &Clock, pick: impl Fn(&ItemKind) -> bool) -> Vec<Span> {
    let mut out: Vec<Span> = Vec::new();
    let mut turn = u32::MAX;
    let mut start: Option<f32> = None;
    let mut end: Option<f32> = None;
    for (index, item) in data.items.iter().enumerate() {
        if !pick(&item.kind) {
            continue;
        }
        if item.turn != turn {
            if let (Some(start), Some(end)) = (start, end) {
                out.push(Span {
                    start,
                    len: (end - start).max(MARK_MIN),
                });
            }
            turn = item.turn;
            start = clock.fraction(index);
            end = start;
            continue;
        }
        end = clock.fraction(index).or(end);
    }
    if let (Some(start), Some(end)) = (start, end) {
        out.push(Span {
            start,
            len: (end - start).max(MARK_MIN),
        });
    }
    out
}

fn lane(label: &str, spans: Vec<Span>, tint: Color, dashed: bool, k: &Kit) -> El {
    // Each mark is placed on its own full-width layer, from the track's start:
    // a mark's minimum width then never pushes the marks after it, however
    // many there are.
    let mut track = el().key("track").grow(1.0).h(10.0).mr(space::S3);
    for segment in spans {
        // A mark's length is a fraction of the track, but a mark is never
        // drawn thinner than its minimum; it starts early enough that its
        // minimum still ends at the track's end, never past it.
        let len = segment.len.clamp(MARK_MIN, 1.0);
        let start = segment.start.min(1.0 - len);
        let mut layer = row()
            .pin(Some(0.0), Some(0.0), Some(0.0), None)
            .h(10.0)
            .justify_start();
        if start > 0.0 {
            layer = layer.child(el().w_frac(start).h(1.0).shrink());
        }
        let segment = Span { start, len };
        let seg = if dashed {
            // The drawing's observer lane: `repeating-linear-gradient(90deg,
            // ink 0 2px, transparent 2px 5px)` — 2pt bars on a 5pt pitch,
            // as many as the segment can hold, the rest clipped.
            let mut bars = row()
                .w_frac(segment.len)
                .h(6.0)
                .mt(2.0)
                .gap(3.0)
                .clip_rounded(0.0);
            // Enough bars for the widest track the window allows; the clip
            // trims the rest.
            let count = ((segment.len * measure::LANE_TRACK_MAX) / 5.0).ceil() as usize + 1;
            for _ in 0..count {
                bars = bars.child(el().w(2.0).h(6.0).fill(tint));
            }
            bars
        } else {
            el().w_frac(segment.len)
                .h(6.0)
                .mt(2.0)
                .radius(1.0)
                .fill(tint)
        };
        track = track.child(layer.child(seg));
    }
    row()
        .key(format!("lane:{label}"))
        .w_full()
        .h(size::LANE)
        .center_y()
        .child(
            text(label)
                .font(k.ty.small)
                .color(k.c.text_faint)
                .w(measure::LANE_LABEL)
                .pl(space::S3),
        )
        .child(track)
}

fn axis(clock: &Clock, k: &Kit) -> El {
    // The drawing's `.axis .tr`: the labels sit inside the track that follows
    // the label column, at 0/25/50/75% left-aligned and the last flush right.
    // Four quarter cells hold the first four; the last ends the track.
    let labels = 5;
    let mut track = row()
        .key("traj-axis-track")
        .grow(1.0)
        .min_w(0.0)
        .mr(space::S3);
    let mut marks: Vec<El> = Vec::new();
    // The marks are working time since the session began, not the clock on
    // the wall: how far into the work each point is.
    for index in 0..labels {
        let fraction = index as f64 / (labels - 1) as f64;
        let label = short_duration((clock.len * fraction).round() as i64);
        marks.push(text(label).font(k.ty.small).color(k.c.text_faint));
    }
    // Quarters 1–3 hold one label each; the last quarter holds the 75% label
    // at its start and the 100% label at its end.
    let last = marks.pop().expect("five axis labels");
    let fourth = marks.pop().expect("five axis labels");
    for mark in marks {
        track = track.child(row().w_frac(0.25).child(mark));
    }
    track = track.child(
        row()
            .grow(1.0)
            .min_w(0.0)
            .child(fourth)
            .child(spacer())
            .child(last),
    );
    row()
        .key("traj-axis")
        .w_full()
        .h(size::AXIS)
        .child(el().w(measure::LANE_LABEL))
        .child(track)
}
/// A judge that fails the same way for every judgment is one problem, not many:
/// it is said once, above the list, with a way to the screen that measures it.
fn systematic(_state: &AppState, data: &SessionData) -> Option<String> {
    let mut failures = 0;
    let mut judgments = 0;
    let mut reason: Option<String> = None;
    for item in &data.items {
        if let ItemKind::Proxy { info } = &item.kind {
            judgments += 1;
            if let Some(error) = &info.error {
                failures += 1;
                if reason.is_none() {
                    reason = Some(error.clone());
                }
            }
        }
    }
    if failures > 0 && failures == judgments {
        reason
    } else {
        None
    }
}

fn systematic_alert(state: &AppState, data: &SessionData, k: &Kit) -> Option<El> {
    let _ = state;
    let reason = systematic(state, data)?;
    let node = data
        .ownership
        .as_ref()
        .map(ow_node)
        .unwrap_or_else(|| "このノード".to_owned());
    Some(
        row()
            .key("traj-systematic")
            .w_full()
            .min_h(size::HEAD - 14.0)
            .px(space::S5)
            .gap(space::S3)
            .center_y()
            .fill(k.c.warning.bg)
            .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k.c.warning.border)
            .child(badge("observer", Tone::Warn, k))
            .child(
                text("このセッションの判定はすべて同じ原因で失敗しています")
                    .font(k.ty.small)
                    .color(k.c.warning.fg),
            )
            .child(
                text(reason)
                    .font(k.ty.mono)
                    .color(k.c.text_faint)
                    .grow(1.0)
                    .truncate(),
            )
            .child(
                text(format!("{node} の失敗率を運用で見る →"))
                    .font(k.ty.small)
                    .color(k.c.text_accent)
                    .on_press_tx(|s: &mut AppState, tx| s.open_ops(crate::app::OpsTab::Nodes, tx)),
            ),
    )
}

fn ow_node(ownership: &crate::model::SessionOwnership) -> String {
    ownership.node_id.clone()
}

fn inspector(state: &AppState, data: &SessionData, rows: &[TrajRow], k: &Kit) -> El {
    let selected = state
        .traj_selected
        .as_deref()
        .and_then(|key| find_row(data, rows, key));
    let mut body = col().w_full().gap(space::S1).padding(space::S4);
    match selected {
        Some(TrajRow::Item(index)) => body = body.children(detail(state, data, index, k)),
        Some(TrajRow::Turn(turn)) => {
            let summary = build_turns(data)
                .into_iter()
                .find(|summary| summary.turn == turn)
                .unwrap_or_default();
            body = body
                .child(heading(&format!("ターン {turn}"), None, k))
                .child(kv(
                    "所要",
                    &short_duration(summary.duration),
                    measure::KV_KEY,
                    false,
                    k,
                ))
                .child(kv(
                    "ツール",
                    &summary.steps.to_string(),
                    measure::KV_KEY,
                    false,
                    k,
                ))
                .child(kv(
                    "トークン",
                    &summary.tokens.to_string(),
                    measure::KV_KEY,
                    false,
                    k,
                ))
                .child(
                    text(summary.question)
                        .font(k.ty.body)
                        .color(k.c.text_base)
                        .w_full(),
                );
        }
        Some(TrajRow::Fold { count, .. }) => {
            body = body.child(kv(
                "まとめた行",
                &count.to_string(),
                measure::KV_KEY,
                false,
                k,
            ));
        }
        Some(TrajRow::Boundary(index)) => {
            body = body.children(detail(state, data, index, k));
        }
        Some(TrajRow::Empty) | None => {
            body = body.child(
                text("行を選ぶと、その記録をここに出します。")
                    .font(k.ty.small)
                    .color(k.c.text_faint),
            );
        }
    }
    // As the ops inspector: the drawing's width while there is room, a
    // narrower reading width before the list is squeezed.
    col()
        .key("traj-detail")
        .w(measure::TRAJ_DETAIL)
        .shrink()
        .min_w(measure::DETAIL_MIN)
        .min_h(0.0)
        .border_sides([0.0, 0.0, 0.0, size::HAIRLINE], k.c.border_base)
        .fill(k.c.bg_base)
        .scroll(ScrollSpec::default())
        .child(body)
}

/// The drawing's `.detail h4`: the verdict badge first, then what it is about.
fn heading(title: &str, badge_el: Option<El>, k: &Kit) -> El {
    let mut line = row()
        .w_full()
        .mb(space::S3)
        .mt(space::S4)
        .gap(space::S3)
        .center_y();
    if let Some(badge_el) = badge_el {
        line = line.child(badge_el);
    }
    line.child(text(title).font(k.ty.small_medium).color(k.c.text_base))
}

fn detail(state: &AppState, data: &SessionData, index: usize, k: &Kit) -> Vec<El> {
    let Some(item) = data.render_item(index) else {
        return vec![el().h(0.0)];
    };
    let mut out = Vec::new();
    match &item.kind {
        ItemKind::Guard { info } => out.extend(guard_detail(state, data, info, &item, k)),
        ItemKind::Proxy { info } => out.extend(observer_detail(state, data, info, &item, k)),
        ItemKind::Tool {
            name,
            args,
            status,
            output,
            is_error,
            ..
        } => {
            out.push(heading(
                name,
                Some(badge(status.label(), Tone::Plain, k)),
                k,
            ));
            out.push(kv(
                "要約",
                &tool_summary(name, args),
                measure::KV_KEY,
                false,
                k,
            ));
            out.push(kv("時刻", &when(&item.ts), measure::KV_KEY, true, k));
            if let Some(event_id) = &item.event_id {
                out.push(kv(
                    "イベント",
                    &crate::view::widgets::event_label(event_id),
                    measure::KV_KEY,
                    true,
                    k,
                ));
            }
            if !output.is_empty() {
                out.push(heading("出力", None, k));
                out.push(expandable(
                    state,
                    &format!("{}:output", item.id),
                    output,
                    if *is_error {
                        Body::Quote {
                            tint: k.c.danger.fg,
                            fill: color::guard_fill(),
                        }
                    } else {
                        Body::Code
                    },
                    k,
                ));
            }
        }
        ItemKind::User {
            text: body, steer, ..
        } => {
            out.push(heading(if *steer { "介入" } else { "人間" }, None, k));
            out.push(kv("時刻", &when(&item.ts), measure::KV_KEY, true, k));
            out.push(expandable(
                state,
                &format!("{}:body", item.id),
                body,
                Body::Quote {
                    tint: color::observer(),
                    fill: k.c.layer_02,
                },
                k,
            ));
        }
        ItemKind::AssistantText { text: body, .. } => {
            out.push(heading("エージェント", None, k));
            out.push(kv("時刻", &when(&item.ts), measure::KV_KEY, true, k));
            out.push(expandable(
                state,
                &format!("{}:body", item.id),
                body,
                Body::Quote {
                    tint: k.c.text_faint,
                    fill: k.c.layer_02,
                },
                k,
            ));
        }
        ItemKind::System { kind, text: body } => {
            out.push(heading(kind, None, k));
            out.push(kv("時刻", &when(&item.ts), measure::KV_KEY, true, k));
            out.push(expandable(
                state,
                &format!("{}:body", item.id),
                body,
                Body::Plain,
                k,
            ));
        }
        ItemKind::NeedsHuman { info } => {
            out.push(heading(
                "needs_human",
                Some(badge(&info.mode, Tone::Warn, k)),
                k,
            ));
            out.push(kv("時刻", &when(&item.ts), measure::KV_KEY, true, k));
            out.push(expandable(
                state,
                &format!("{}:body", item.id),
                &info.summary,
                Body::Quote {
                    tint: k.c.warning.fg,
                    fill: k.c.warning.bg,
                },
                k,
            ));
        }
        ItemKind::Thinking { text: body, .. } => {
            out.push(heading("思考", None, k));
            out.push(kv("時刻", &when(&item.ts), measure::KV_KEY, true, k));
            out.push(expandable(
                state,
                &format!("{}:body", item.id),
                body,
                Body::Plain,
                k,
            ));
        }
        ItemKind::Error { text: body } => {
            out.push(heading("エラー", None, k));
            out.push(kv("時刻", &when(&item.ts), measure::KV_KEY, true, k));
            out.push(expandable(
                state,
                &format!("{}:body", item.id),
                body,
                Body::Quote {
                    tint: k.c.danger.fg,
                    fill: color::guard_fill(),
                },
                k,
            ));
        }
    }
    // The drawing's 生イベント: the record itself, for when the summary above
    // is not enough to tell what happened.
    if let Some(raw) = item
        .event_id
        .as_deref()
        .and_then(|event_id| data.raw_event(event_id))
    {
        out.push(heading("生イベント", None, k));
        out.push(expandable(
            state,
            &format!("{}:raw", item.id),
            &raw.json,
            Body::Code,
            k,
        ));
    }
    out
}

fn guard_detail(
    state: &AppState,
    data: &SessionData,
    info: &GuardInfo,
    item: &crate::model::TimelineItem,
    k: &Kit,
) -> Vec<El> {
    let summary = if info.action.is_some() {
        info.command
            .clone()
            .unwrap_or_else(|| info.tool_name.clone())
    } else {
        info.tool_name.clone()
    };
    let mut out = vec![heading(
        &truncate(&summary, 48),
        Some(badge(
            if info.outcome == "block" {
                "guard 停止"
            } else {
                "guard 警告"
            },
            Tone::Error,
            k,
        )),
        k,
    )];
    let mut kv_col = col().w_full().gap(space::S1);
    kv_col = kv_col
        .child(kv(
            "action",
            info.action.as_deref().unwrap_or("—"),
            measure::KV_KEY,
            true,
            k,
        ))
        .child(kv("mode", &info.mode, measure::KV_KEY, false, k))
        .child(kv(
            "対象",
            info.tool_call_id.as_deref().unwrap_or("—"),
            measure::KV_KEY,
            true,
            k,
        ))
        // Where the decision was made, as recorded on its event — not who owns
        // the session now, which may be another node after a resume.
        .child(kv(
            "ノード",
            &data
                .raw_event(&info.event_id)
                .map(|raw| format!("{} · gen {}", raw.node_id, raw.generation))
                .unwrap_or_else(|| "—".to_owned()),
            measure::KV_KEY,
            false,
            k,
        ))
        .child(kv("時刻", &when(&item.ts), measure::KV_KEY, true, k))
        .child(kv(
            "イベント",
            &crate::view::widgets::event_label(&info.event_id),
            measure::KV_KEY,
            true,
            k,
        ));
    out.push(kv_col);
    out.push(heading("エージェントへの返答", None, k));
    out.push(quote(
        &info.detail,
        None,
        k.c.danger.fg,
        color::guard_fill(),
        k,
    ));
    if let Some(next) = next_step_after(state, data, &item.id) {
        out.push(
            text(format!("→ 次のステップ: {next}"))
                .font(k.ty.small)
                .color(k.c.text_accent)
                .w_full()
                .mb(space::S4),
        );
    }
    out.push(heading("同じステップへの observer 判定", None, k));
    // A judgment names the event it looked at: the call's entry or, where the
    // call and its result are two entries, the result's.
    let mut targets: Vec<&str> = Vec::new();
    if let Some(call) = data.items.iter().find(|candidate| match &candidate.kind {
        ItemKind::Tool { tool_call_id, .. } => {
            Some(tool_call_id.as_str()) == info.tool_call_id.as_deref()
        }
        _ => false,
    }) {
        targets.extend(call.event_id.as_deref());
    }
    if let Some(call_id) = info.tool_call_id.as_deref() {
        targets.extend(data.tool_result_event(call_id));
    }
    targets.extend(item.event_id.as_deref());
    let judgments: Vec<&ProxyInfo> = data
        .items
        .iter()
        .filter_map(|candidate| match &candidate.kind {
            ItemKind::Proxy { info } => Some(info),
            _ => None,
        })
        .filter(|judgment| {
            judgment
                .target_event_id
                .as_deref()
                .is_some_and(|target| targets.contains(&target))
        })
        .collect();
    if judgments.is_empty() {
        out.push(
            text("このステップへの判定はありません")
                .font(k.ty.small)
                .color(k.c.text_faint),
        );
    } else {
        // Each judgment is headed by its stage, as the drawing's `stage 1 ·
        // turn_end`, so two of them about one step stay two groups.
        for (index, judgment) in judgments.into_iter().enumerate() {
            let verdict = if judgment.error.is_some() {
                "失敗（silent 扱い）".to_owned()
            } else {
                judgment.decision.clone()
            };
            let stage = match &judgment.hook {
                Some(hook) => format!("{} · {hook}", judgment.stage),
                None => judgment.stage.to_string(),
            };
            let stage_line = kv("stage", &stage, measure::KV_KEY, false, k);
            out.push(if index > 0 {
                stage_line.mt(space::S3)
            } else {
                stage_line
            });
            out.push(kv("結果", &verdict, measure::KV_KEY, false, k));
            out.push(kv(
                "所要",
                &judgment
                    .duration_ms
                    .map(|ms| format!("{:.1}s", ms as f64 / 1000.0))
                    .unwrap_or_else(|| "—".to_owned()),
                measure::KV_KEY,
                false,
                k,
            ));
        }
    }
    out
}

fn next_step_after(state: &AppState, data: &SessionData, item_id: &str) -> Option<String> {
    let _ = state;
    let index = data.items.iter().position(|item| item.id == item_id)?;
    data.items
        .iter()
        .skip(index + 1)
        .find_map(|item| match &item.kind {
            ItemKind::Tool { name, args, .. } => {
                Some(format!("{name} {}", tool_summary(name, args)))
            }
            ItemKind::AssistantText { text, .. } => Some(one_line(text)),
            _ => None,
        })
}

fn observer_detail(
    _state: &AppState,
    _data: &SessionData,
    info: &ProxyInfo,
    item: &crate::model::TimelineItem,
    k: &Kit,
) -> Vec<El> {
    let verdict = if info.error.is_some() {
        "失敗".to_owned()
    } else {
        info.decision.clone()
    };
    let mut out = vec![heading(
        "observer 判定",
        Some(badge(
            &verdict,
            if info.error.is_some() {
                Tone::Error
            } else {
                Tone::Observer
            },
            k,
        )),
        k,
    )];
    let mut kv_col = col().w_full().gap(space::S1);
    kv_col = kv_col
        .child(kv(
            "stage",
            &format!("{} · {}", info.stage, info.hook.as_deref().unwrap_or("—")),
            measure::KV_KEY,
            false,
            k,
        ))
        .child(kv("mode", &info.mode, measure::KV_KEY, false, k))
        .child(kv("時刻", &when(&item.ts), measure::KV_KEY, true, k));
    if let Some(duration) = info.duration_ms {
        kv_col = kv_col.child(kv(
            "所要",
            &format!("{:.1}s", duration as f64 / 1000.0),
            measure::KV_KEY,
            false,
            k,
        ));
    }
    if let Some(target) = &info.target_event_id {
        kv_col = kv_col.child(kv(
            "対象",
            &crate::view::widgets::event_label(target),
            measure::KV_KEY,
            true,
            k,
        ));
    }
    out.push(kv_col);
    if let Some(error) = &info.error {
        out.push(quote(error, None, k.c.warning.fg, k.c.warning.bg, k));
    }
    if let Some(summary) = &info.summary {
        out.push(quote(
            summary,
            None,
            color::observer(),
            color::observer_fill(),
            k,
        ));
    }
    if let Some(suppressed) = &info.suppressed {
        out.push(kv("抑制", suppressed, measure::KV_KEY, false, k));
    }
    if let Some(reason) = &info.reason {
        out.push(text(reason).font(k.ty.small).color(k.c.text_muted).w_full());
    }
    if !info.unit_ids.is_empty() {
        out.push(kv_el(
            "Memory",
            text(info.unit_ids.join(", "))
                .font(k.ty.small)
                .color(k.c.text_base),
            measure::KV_KEY,
            k,
        ));
    }
    if !info.evidence.is_empty() {
        out.push(evidence_chips(&info.evidence, k, &item.id));
    }
    out
}

fn find_row(data: &SessionData, rows: &[TrajRow], key: &str) -> Option<TrajRow> {
    rows.iter().copied().find(|row| row_key(data, *row) == key)
}

/// The row a compaction or branch summary takes in the trajectory.
pub fn boundary_key(item_id: &str) -> String {
    format!("{item_id}:boundary")
}

pub fn row_key(data: &SessionData, row: TrajRow) -> String {
    match row {
        TrajRow::Turn(turn) => format!("turn:{turn}"),
        TrajRow::Item(index) => data
            .render_item(index)
            .map(|item| item.id)
            .unwrap_or_else(|| format!("item:{index}")),
        TrajRow::Fold { first, .. } => data
            .items
            .get(first)
            .map(|item| format!("fold:{}", item.id))
            .unwrap_or_else(|| format!("fold:{first}")),
        TrajRow::Boundary(index) => data
            .items
            .get(index)
            .map(|item| boundary_key(&item.id))
            .unwrap_or_else(|| format!("boundary:{index}")),
        TrajRow::Empty => "empty".to_owned(),
    }
}

fn render_row(
    state: &AppState,
    rows: &[TrajRow],
    turns: &[TurnSummary],
    clock: &[f64],
    index: usize,
) -> El {
    let Some(row_entry) = rows.get(index) else {
        return el().h(0.0);
    };
    let k = crate::view::kit();
    let k = &k;
    match *row_entry {
        TrajRow::Turn(turn) => {
            let summary = turns.get(turn as usize).cloned().unwrap_or_default();
            let collapsed = state.is_turn_collapsed(turn);
            row()
                .key(format!("turn:{turn}"))
                .w_full()
                .h(size::TURN)
                .px(space::S5)
                .gap(space::S3)
                .center_y()
                .fill(k.c.layer_01)
                .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k.c.border_base)
                .hover_fill(k.c.hover)
                .on_press_tx(move |s: &mut AppState, tx| s.toggle_turn(turn, tx))
                .child(
                    rune::icon(
                        if collapsed {
                            &icons::TRIANGLE_RIGHT
                        } else {
                            &icons::TRIANGLE_DOWN
                        },
                        10.0,
                    )
                    .color(k.c.text_faint),
                )
                .child(
                    text(format!("ターン {turn}"))
                        .font(k.ty.small)
                        .color(k.c.text_base),
                )
                .child(
                    text(one_line(&summary.question))
                        .font(k.ty.small)
                        .color(k.c.text_muted)
                        .grow(1.0)
                        .truncate(),
                )
                .child(
                    text(short_duration(summary.duration))
                        .font(k.ty.small)
                        .color(k.c.text_muted),
                )
                .child(
                    text(format!("{} ツール", summary.steps))
                        .font(k.ty.small)
                        .color(k.c.text_muted),
                )
                .child(
                    text(format!(
                        "{} tok",
                        crate::model::short_tokens(summary.tokens)
                    ))
                    .font(k.ty.small)
                    .color(k.c.text_muted),
                )
                .child(
                    text(summary.cost.clone())
                        .font(k.ty.small)
                        .color(k.c.text_muted),
                )
        }
        TrajRow::Fold { first, count } => {
            let k = &k;
            let Some(data) = state.selected_data() else {
                return el().h(0.0);
            };
            let Some(item) = data.items.get(first) else {
                return el().h(0.0);
            };
            let names = data
                .items
                .iter()
                .skip(first)
                .take(count)
                .filter_map(|item| match &item.kind {
                    ItemKind::Tool { name, .. } => Some(name.clone()),
                    _ => None,
                })
                .collect::<Vec<_>>();
            let mut counts: Vec<(String, usize)> = Vec::new();
            for name in names {
                match counts.iter_mut().find(|(existing, _)| *existing == name) {
                    Some((_, seen)) => *seen += 1,
                    None => counts.push((name, 1)),
                }
            }
            let summary = counts
                .iter()
                .map(|(name, seen)| format!("{name} {seen}"))
                .collect::<Vec<_>>()
                .join(" · ");
            let first_id = item.id.clone();
            row()
                .key(format!("fold:{first_id}"))
                .w_full()
                .h(size::FOLD)
                .pl(measure::WHO)
                .gap(space::S2)
                .center_y()
                .child(rune::icon(&icons::TRIANGLE_RIGHT, 8.0).color(k.c.text_faint))
                .child(
                    text(format!("平凡な {count} ステップ（{summary}）"))
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                )
                .on_press(move |s: &mut AppState| s.toggle_fold(first_id.clone()))
        }
        TrajRow::Boundary(index) => {
            let k = &k;
            let Some(data) = state.selected_data() else {
                return el().h(0.0);
            };
            let Some(item) = data.render_item(index) else {
                return el().h(0.0);
            };
            let (kind, body) = match &item.kind {
                ItemKind::System { kind, text: body } => (kind.as_str(), one_line(body)),
                _ => ("", String::new()),
            };
            let label = if kind == "branch_summary" {
                "branch summary"
            } else {
                "compaction"
            };
            let key = crate::view::trajectory::row_key(data, *row_entry);
            let selected = state.traj_selected.as_deref() == Some(key.as_str());
            let select = key.clone();
            row()
                .key(key)
                .w_full()
                .h(size::BOUNDARY)
                .pl(measure::WHO)
                .pr(space::S5)
                .gap(space::S3)
                .center_y()
                .role("button")
                .fill(if selected { k.c.pressed } else { k.c.page })
                .on_press_tx(move |s: &mut AppState, tx| s.select_traj_row(select.clone(), tx))
                .child(
                    text(format!("{label} · {body}"))
                        .font(k.ty.small)
                        .color(k.c.text_faint)
                        .shrink()
                        .min_w(0.0)
                        .max_w(measure::TRAJ_BOUNDARY_TEXT)
                        .truncate(),
                )
                .child(el().grow(1.0).h(1.0).fill(k.c.border_base))
        }
        TrajRow::Item(item_index) => step_row(state, clock, item_index),
        TrajRow::Empty => col().key("traj-empty").w_full().padding(space::S5).child(
            text(if state.traj_query().is_empty() {
                "このレンズに当てはまる行はありません。".to_owned()
            } else {
                format!("「{}」に当てはまる行はありません。", state.traj_query())
            })
            .font(k.ty.small)
            .color(k.c.text_faint),
        ),
    }
}

fn step_row(state: &AppState, clock: &[f64], index: usize) -> El {
    let Some(data) = state.selected_data() else {
        return el().h(0.0);
    };
    let Some(item) = data.render_item(index) else {
        return el().h(0.0);
    };
    let k = crate::view::kit();
    let k = &k;
    let key = item.id.clone();
    let selected = state.traj_selected.as_deref() == Some(item.id.as_str());
    let select = {
        let key = key.clone();
        move |s: &mut AppState, tx: &mut rune::Tx| s.select_traj_row(key.clone(), tx)
    };
    let (who, who_tint, body, body_tint, right, bad, child) = match &item.kind {
        ItemKind::Tool {
            status, is_error, ..
        } => (
            "ツール".to_owned(),
            k.c.text_faint,
            row_text(&item.kind),
            if *is_error {
                color::failure_text()
            } else {
                k.c.text_base
            },
            // The drawing's right column: how long the call took.
            match status {
                crate::model::ToolStatus::Running => "実行中".to_owned(),
                _ => data
                    .tool_duration(index)
                    .map(crate::view::widgets::call_duration)
                    .unwrap_or_else(|| step_took(data, clock, index)),
            },
            *is_error,
            false,
        ),
        ItemKind::Proxy { info } => {
            let failed = info.error.is_some();
            let text_ = row_text(&item.kind);
            (
                "observer".to_owned(),
                if failed {
                    color::failure_ink()
                } else {
                    color::observer()
                },
                text_,
                if failed {
                    k.c.warning.fg
                } else {
                    k.c.text_muted
                },
                info.mode.clone(),
                failed,
                true,
            )
        }
        ItemKind::Guard { info } => (
            "guard".to_owned(),
            k.c.danger.fg,
            row_text(&item.kind),
            color::failure_text(),
            info.mode.clone(),
            true,
            true,
        ),
        ItemKind::System { .. } => (
            "ハーネス".to_owned(),
            k.c.text_faint,
            row_text(&item.kind),
            k.c.text_muted,
            step_took(data, clock, index),
            false,
            false,
        ),
        ItemKind::User { steer, .. } => (
            if *steer { "介入" } else { "人間" }.to_owned(),
            k.c.text_faint,
            row_text(&item.kind),
            k.c.text_base,
            step_took(data, clock, index),
            false,
            false,
        ),
        ItemKind::AssistantText { .. } => (
            "エージェント".to_owned(),
            k.c.text_faint,
            row_text(&item.kind),
            k.c.text_base,
            step_took(data, clock, index),
            false,
            false,
        ),
        ItemKind::NeedsHuman { .. } => (
            "要対応".to_owned(),
            k.c.warning.fg,
            row_text(&item.kind),
            k.c.warning.fg,
            step_took(data, clock, index),
            true,
            false,
        ),
        ItemKind::Thinking { .. } => (
            "思考".to_owned(),
            k.c.text_faint,
            row_text(&item.kind),
            k.c.text_muted,
            step_took(data, clock, index),
            false,
            false,
        ),
        ItemKind::Error { .. } => (
            "エラー".to_owned(),
            k.c.danger.fg,
            row_text(&item.kind),
            color::failure_text(),
            step_took(data, clock, index),
            true,
            false,
        ),
    };
    row()
        .key(key)
        .w_full()
        .h(size::E)
        .pl(if child { measure::WHO } else { space::S5 })
        .pr(space::S5)
        .gap(space::S3)
        .center_y()
        .fill(if selected { k.c.pressed } else { k.c.page })
        .hover_fill(k.c.hover)
        .on_press_tx(select)
        .child(text(who).font(k.ty.small).color(who_tint).w(measure::WHO))
        .child(
            text(body)
                .font(k.ty.small)
                .color(body_tint)
                .grow(1.0)
                .truncate(),
        )
        .child(text(right).font(k.ty.small).color(if bad {
            color::failure_text()
        } else {
            k.c.text_faint
        }))
}

/// When something happened, in full: the list says how long a step took, and
/// the inspector is where its date and time are read. The inspector names the
/// moment exactly, so the date is always present.
fn when(ts: &str) -> String {
    chrono::DateTime::parse_from_rfc3339(ts)
        .map(|time| {
            time.with_timezone(&chrono::Local)
                .format("%Y-%m-%d %H:%M:%S")
                .to_string()
        })
        .unwrap_or_else(|_| "—".to_owned())
}

/// How an inspector block draws its text.
#[derive(Clone, Copy)]
enum Body {
    /// A statement, with a rail in the colour of who said it.
    Quote { tint: Color, fill: Color },
    /// Prose the harness wrote.
    Plain,
    /// A record or an output: mono, boxed.
    Code,
}

/// Lines an inspector block shows before it asks to be opened.
const BLOCK_LINES: usize = 12;
/// Characters likewise, for text that runs long without breaking.
const BLOCK_CHARS: usize = 1200;

/// A block of text the inspector shows whole when it is short, and the start
/// of with a press to read the rest when it is not.
fn expandable(state: &AppState, key: &str, body: &str, look: Body, k: &Kit) -> El {
    let open = state.is_expanded(key);
    let lines = body.lines().count();
    let chars = body.chars().count();
    let long = lines > BLOCK_LINES || chars > BLOCK_CHARS;
    let shown = if long && !open {
        let head: String = body
            .lines()
            .take(BLOCK_LINES)
            .collect::<Vec<_>>()
            .join("\n");
        let mut head: String = head.chars().take(BLOCK_CHARS).collect();
        head.push('…');
        head
    } else {
        body.to_owned()
    };
    let content = match look {
        Body::Quote { tint, fill } => quote(&shown, None, tint, fill, k).mb(0.0),
        Body::Plain => text(shown)
            .font(k.ty.small)
            .color(k.c.text_muted)
            .w_full()
            .wrap_anywhere()
            .selectable(true),
        Body::Code => col()
            .w_full()
            .padding(space::S3)
            .radius(radius::R1)
            .border(size::HAIRLINE, k.c.border_base)
            .fill(k.c.layer_01)
            .child(
                text(shown)
                    // The drawing's `pre`: 11/16 mono.
                    .font(
                        rune::TextStyle {
                            size: 11.0,
                            ..k.ty.mono
                        }
                        .lh(16.0),
                    )
                    .color(k.c.text_muted)
                    .w_full()
                    .wrap_anywhere()
                    .selectable(true),
            ),
    };
    let mut block = col()
        .key(key.to_owned())
        .w_full()
        .gap(space::S1)
        .child(content);
    if long {
        let toggle_key = key.to_owned();
        block = block.child(
            text(if open {
                "折りたたむ".to_owned()
            } else {
                format!("すべて表示（{lines} 行 · {chars} 文字）")
            })
            .key(format!("{key}:toggle"))
            .role("button")
            .font(k.ty.small)
            .color(k.c.text_accent)
            .on_press(move |s: &mut AppState| s.toggle_expanded(toggle_key.clone())),
        );
    }
    block.mb(space::S2)
}

/// A row's text on one line: line breaks and runs of space become one
/// space, so the row's ellipsis is the only cut and nothing spills below it.
fn one_line(text: &str) -> String {
    text.split_whitespace().collect::<Vec<_>>().join(" ")
}

/// How long a step took, on the working clock: until the next record of the
/// same turn. The last record of a turn ended it, so it took nothing more.
fn step_took(data: &SessionData, clock: &[f64], index: usize) -> String {
    let Some(item) = data.items.get(index) else {
        return String::new();
    };
    let next = data
        .items
        .get(index + 1)
        .filter(|next| next.turn == item.turn)
        .and(clock.get(index + 1));
    match (clock.get(index), next) {
        (Some(start), Some(end)) => crate::view::widgets::call_duration((end - start).max(0.0)),
        _ => "—".to_owned(),
    }
}

fn decision_word(decision: &str) -> String {
    match decision {
        "silent" => "静観".to_owned(),
        "steer" => "介入".to_owned(),
        "needs_human" => "人間に確認".to_owned(),
        other => other.to_owned(),
    }
}

fn visible(item: &ItemKind, lens: Lens) -> bool {
    // A prompt is the turn's header, not a row under it; a steer is a row.
    if matches!(item, ItemKind::User { steer: false, .. }) {
        return false;
    }
    match lens {
        Lens::All => true,
        Lens::Abnormal => match item {
            ItemKind::Tool { is_error, .. } => *is_error,
            ItemKind::Guard { info } => info.outcome == "block",
            ItemKind::Proxy { info } => info.error.is_some(),
            ItemKind::Error { .. } => true,
            _ => false,
        },
        Lens::Intervene => match item {
            ItemKind::Guard { .. } => true,
            ItemKind::NeedsHuman { .. } => true,
            ItemKind::User { steer: true, .. } => true,
            ItemKind::Proxy { info } => info.decision != "silent",
            _ => false,
        },
        Lens::Context => match item {
            ItemKind::System { kind, .. } => {
                kind == "compaction"
                    || kind == "branch_summary"
                    || kind == "memory_core"
                    || kind == "hidden_record"
            }
            ItemKind::AssistantText { .. } => true,
            ItemKind::Thinking { .. } => true,
            _ => false,
        },
    }
}

/// The trajectory rows: every turn opens with its header, then its steps. A
/// verdict follows the step it judged, so it reads under it; a compaction is a
/// boundary, not a row with a who-column.
fn build_rows(data: &SessionData, state: &AppState) -> Vec<TrajRow> {
    let query = state.traj_query();
    let filtered = state.lens != Lens::All || !query.is_empty();
    let mut per_turn: Vec<(u32, Vec<TrajRow>)> = Vec::new();
    for row in state.rows_of(data) {
        let turn = match row {
            crate::model::SessionRow::Fold { first, .. } => {
                data.items.get(first).map(|item| item.turn).unwrap_or(0)
            }
            crate::model::SessionRow::Item(index) => match data.render_item(index) {
                Some(item) => item.turn,
                None => continue,
            },
        };
        let keep = match row {
            crate::model::SessionRow::Fold { .. } => {
                state.lens == Lens::All || state.lens == Lens::Context
            }
            crate::model::SessionRow::Item(index) => data.render_item(index).is_some_and(|item| {
                visible(&item.kind, state.lens) && matches_query(data, index, query)
            }),
        };
        if !keep {
            continue;
        }
        let entry = match row {
            crate::model::SessionRow::Fold { first, count } => TrajRow::Fold { first, count },
            crate::model::SessionRow::Item(index) => {
                if matches!(
                    data.render_item(index).map(|item| item.kind),
                    Some(ItemKind::System { ref kind, .. })
                        if kind == "compaction" || kind == "branch_summary"
                ) {
                    TrajRow::Boundary(index)
                } else {
                    TrajRow::Item(index)
                }
            }
        };
        if let Some((_, items)) = per_turn.iter_mut().find(|(known, _)| *known == turn) {
            items.push(entry);
        } else {
            per_turn.push((turn, vec![entry]));
        }
    }
    // Every turn that exists gets its header: even a turn whose only record is
    // its prompt has to appear, or its question disappears from review.
    let mut present: Vec<u32> = Vec::new();
    for item in &data.items {
        if !present.contains(&item.turn) {
            present.push(item.turn);
        }
    }
    let mut rows: Vec<TrajRow> = Vec::new();
    for turn in present {
        let items = match per_turn.iter().position(|(known, _)| *known == turn) {
            Some(index) => per_turn.remove(index).1,
            None => Vec::new(),
        };
        if items.is_empty() && filtered {
            continue;
        }
        rows.push(TrajRow::Turn(turn));
        if state.is_turn_collapsed(turn) {
            continue;
        }
        rows.extend(items);
    }
    if rows.is_empty() || (filtered && !rows.iter().any(|row| !matches!(row, TrajRow::Turn(_)))) {
        rows.push(TrajRow::Empty);
    }
    rows
}

fn matches_query(data: &SessionData, index: usize, query: &str) -> bool {
    if query.is_empty() {
        return true;
    }
    let needle = query.to_lowercase();
    let Some(item) = data.render_item(index) else {
        return false;
    };
    // What the row shows is what a search finds; the full bodies too, since a
    // row only shows their first line.
    let full = match &item.kind {
        ItemKind::User { text, .. }
        | ItemKind::AssistantText { text, .. }
        | ItemKind::System { text, .. }
        | ItemKind::Thinking { text, .. }
        | ItemKind::Error { text } => text.as_str(),
        ItemKind::NeedsHuman { info } => info.summary.as_str(),
        ItemKind::Guard { info } => info.detail.as_str(),
        ItemKind::Tool { .. } | ItemKind::Proxy { .. } => "",
    };
    row_text(&item.kind).to_lowercase().contains(&needle) || full.to_lowercase().contains(&needle)
}

/// The one line a step row shows in the trajectory.
fn row_text(kind: &ItemKind) -> String {
    let joined = |parts: &[&str]| {
        parts
            .iter()
            .filter(|part| !part.trim().is_empty())
            .copied()
            .collect::<Vec<_>>()
            .join(" · ")
    };
    match kind {
        ItemKind::Tool { name, args, .. } => {
            one_line(&format!("{name}  {}", tool_summary(name, args)))
        }
        ItemKind::Proxy { info } => {
            let summary = info.summary.clone().unwrap_or_default();
            match &info.error {
                Some(error) => one_line(&joined(&[
                    &format!("判定失敗 · stage {} {error}", info.stage),
                    &summary,
                ])),
                None => one_line(&joined(&[&decision_word(&info.decision), &summary])),
            }
        }
        ItemKind::Guard { info } => {
            let action = info
                .action
                .clone()
                .unwrap_or_else(|| info.tool_name.clone());
            one_line(&joined(&[
                if info.outcome == "block" {
                    "停止"
                } else {
                    "警告"
                },
                &action,
                &info.detail,
            ]))
        }
        ItemKind::Thinking { redacted: true, .. } => "（伏せられた思考）".to_owned(),
        ItemKind::User { text, .. }
        | ItemKind::AssistantText { text, .. }
        | ItemKind::System { text, .. }
        | ItemKind::Thinking { text, .. }
        | ItemKind::Error { text } => one_line(text),
        ItemKind::NeedsHuman { info } => one_line(&info.summary),
    }
}

/// One summary per turn, indexed by the turn number.
fn build_turns(data: &SessionData) -> Vec<TurnSummary> {
    let mut turns: Vec<TurnSummary> = Vec::new();
    for item in &data.items {
        let turn = item.turn;
        while turns.len() <= turn as usize {
            let next = turns.len() as u32;
            turns.push(TurnSummary {
                turn: next,
                ..Default::default()
            });
        }
        let index = turn as usize;
        if turns[index].started_at.is_empty() {
            turns[index].started_at = item.ts.clone();
        }
        if let ItemKind::User { text, .. } = &item.kind
            && turns[index].question.is_empty()
        {
            turns[index].question = text.clone();
        }
        if matches!(item.kind, ItemKind::Tool { .. }) {
            turns[index].steps += 1;
        }
        // The turn lasts until its last recorded row.
        if let Some(seconds) =
            crate::view::widgets::seconds_between(&turns[index].started_at, &item.ts)
        {
            turns[index].duration = seconds;
        }
        let totals = data.turn_totals(turn);
        if totals.total_tokens > 0 {
            turns[index].tokens = totals.total_tokens;
            turns[index].cost = totals.cost();
        }
    }
    turns
}
