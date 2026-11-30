//! The trajectory screen: the same session, laid out by turn and by judgement.
//!
//! The chat answers "what was said". This answers "what happened, and who
//! decided it": each turn starts with its question and its numbers, every step
//! is one line, and the verdicts about a step sit under that step — the guard
//! that stopped it, the observer that judged it. A lens narrows the view, and
//! the default lens hides nothing, because a judgement that disappears from
//! review is worse than one that is noisy.
//!
//! The inspector on the right shows one row in full, including the same facts
//! the record holds: which event, which hook, which model, how long.

use std::rc::Rc;

use rune::{El, ScrollSpec, col, el, row, spacer, text};
use rune_kit::{Kit, SegmentedControl, Switch};

use crate::app::{AppState, Lens};
use crate::model::{
    GuardInfo, ItemKind, ProxyInfo, SessionData, ToolStatus, tool_summary, truncate,
};
use crate::tokens::{measure, size, space};
use crate::view::widgets::{
    event_label, evidence_chips, kv, kv_mono, local_time, pane_title, short_duration,
};

const FOLD_FROM: usize = 6;

/// One row of the trajectory.
#[derive(Clone, Copy, Debug)]
pub enum TrajRow {
    /// A turn's header: question, duration, tools, tokens.
    Turn(u32),
    /// A transcript item (a step, a message, a verdict, a system event).
    Item(usize),
    /// A run of plain tool calls.
    Fold { first: usize, count: usize },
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
}

pub fn body(state: &AppState, k: &Kit) -> El {
    let Some(data) = state.selected_data() else {
        return col().w_full().grow(1.0).min_h(0.0).center().child(
            text("セッションを選択してください")
                .font(k.ty.body)
                .color(k.c.text_muted),
        );
    };
    let rows = Rc::new(build_rows(data, state.lens));
    let turns = Rc::new(build_turns(data));
    let version = data.structure_version ^ lens_index(state.lens) as u64;
    let key_rows = rows.clone();
    let build_rows_ = rows.clone();
    let build_turns = turns.clone();

    let list = col()
        .key("traj-list")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .scroll(ScrollSpec::default())
        .child(
            col()
                .key("traj-rows")
                .w_full()
                .growth(rune::GrowthSpec::default())
                .virtual_rows(
                    rows.len(),
                    size::ROW_CONTENT,
                    move |state: &AppState, index| state.traj_key(&key_rows, index).into(),
                    move |state: &AppState, index| {
                        render_row(state, &build_rows_, &build_turns, index)
                    },
                )
                .virtual_rows_version(version),
        );

    col()
        .key("trajectory")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .child(header(state, data, k))
        .child(
            row()
                .w_full()
                .grow(1.0)
                .min_h(0.0)
                .child(list)
                .child(inspector(state, data, &rows, k)),
        )
}

fn header(state: &AppState, data: &SessionData, k: &Kit) -> El {
    let stats = data.stats();
    let mut facts = vec![
        format!("{} ターン", stats.usage.turns.max(data.turn as u64)),
        format!("{} ツール（エラー {}）", stats.steps, stats.tool_errors),
        format!("observer 判定 {}", stats.observer_judgments),
    ];
    if stats.observer_failures > 0 {
        facts.push(format!("失敗 {}", stats.observer_failures));
    }
    if stats.steers > 0 {
        facts.push(format!("介入 {}", stats.steers));
    }
    if stats.guard_blocks > 0 {
        facts.push(format!("guard 停止 {}", stats.guard_blocks));
    }
    if stats.compactions > 0 {
        facts.push(format!("compaction {}", stats.compactions));
    }
    if stats.generation > 0 {
        facts.push(format!("gen {}", stats.generation));
    }

    col()
        .key("traj-header")
        .w_full()
        .gap(space::SM)
        .pb(space::SM)
        .border(size::HAIRLINE, k.c.border_base)
        .child(
            row()
                .w_full()
                .gap(space::SM)
                .center_y()
                .child(
                    text(facts.join(" · "))
                        .font(k.ty.small)
                        .color(k.c.text_muted)
                        .grow(1.0)
                        .truncate(),
                )
                .child(
                    text(format!(
                        "{} · {} · {}",
                        stats.usage.short_tokens(),
                        stats.usage.cost(),
                        duration_label(&data.summary.updated_at)
                    ))
                    .font(k.ty.small)
                    .color(k.c.text_faint),
                ),
        )
        .child(
            row()
                .w_full()
                .gap(space::SM)
                .center_y()
                .child(
                    SegmentedControl::new(
                        &[Lens::Abnormal, Lens::Intervene, Lens::Context, Lens::All]
                            .map(|lens| lens.title()),
                        Some(lens_index(state.lens)),
                    )
                    .fit()
                    .on_pick(|s: &mut AppState, index, tx| {
                        let lens = match index {
                            0 => Lens::Abnormal,
                            1 => Lens::Intervene,
                            2 => Lens::Context,
                            _ => Lens::All,
                        };
                        s.set_lens(lens, tx);
                    })
                    .build(k)
                    .key("traj-lens"),
                )
                .child(spacer())
                .child(
                    Switch::new(state.show_silent)
                        .label("静観の判定も表示")
                        .on_toggle_tx(|s: &mut AppState, tx| {
                            let next = !s.show_silent;
                            s.set_show_silent(next, tx);
                        })
                        .build(k)
                        .key("traj-silent"),
                ),
        )
}

fn duration_label(ts: &str) -> String {
    local_time(ts)
}

fn lens_index(lens: Lens) -> usize {
    match lens {
        Lens::Abnormal => 0,
        Lens::Intervene => 1,
        Lens::Context => 2,
        Lens::All => 3,
    }
}

fn inspector(state: &AppState, data: &SessionData, rows: &[TrajRow], k: &Kit) -> El {
    let mut body = col().w_full().gap(space::SM).padding(space::MD);
    body = body.child(pane_title("選択中の行", k));
    let selected = state
        .traj_selected
        .as_deref()
        .and_then(|key| find_row(data, rows, key));
    match selected {
        Some(TrajRow::Item(index)) => body = body.children(item_detail(state, data, index, k)),
        Some(TrajRow::Turn(turn)) => {
            let summary = build_turns(data)
                .into_iter()
                .find(|summary| summary.turn == turn)
                .unwrap_or_default();
            body = body
                .child(kv("ターン", &turn.to_string(), k))
                .child(kv("所要", &short_duration(summary.duration), k))
                .child(kv("ツール", &summary.steps.to_string(), k))
                .child(kv("トークン", &summary.tokens.to_string(), k))
                .child(
                    text(summary.question)
                        .font(k.ty.body)
                        .color(k.c.text_base)
                        .w_full(),
                );
        }
        Some(TrajRow::Fold { count, .. }) => {
            body = body.child(kv("まとめた行", &count.to_string(), k));
        }
        Some(TrajRow::Empty) | None => {
            body = body.child(
                text("左の行を選ぶと、その行の記録をここに出します。")
                    .font(k.ty.small)
                    .color(k.c.text_faint)
                    .w_full(),
            );
        }
    }
    col()
        .key("traj-inspector")
        .w(measure::DETAIL_DEFAULT)
        .min_h(0.0)
        .border(size::HAIRLINE, k.c.border_base)
        .fill(k.c.bg_base)
        .scroll(ScrollSpec::default())
        .child(body)
}

fn find_row(data: &SessionData, rows: &[TrajRow], key: &str) -> Option<TrajRow> {
    rows.iter().copied().find(|row| row_key(data, *row) == key)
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
        TrajRow::Empty => "empty".to_owned(),
    }
}

fn item_detail(state: &AppState, data: &SessionData, index: usize, k: &Kit) -> Vec<El> {
    let Some(item) = data.render_item(index) else {
        return vec![el().h(0.0)];
    };
    let mut out: Vec<El> = Vec::new();
    if let Some(event_id) = &item.event_id {
        out.push(kv_mono("イベント", &event_label(event_id), k));
    }
    out.push(kv("時刻", &local_time(&item.ts), k));
    out.push(kv("ターン", &item.turn.to_string(), k));
    match &item.kind {
        ItemKind::Tool {
            name,
            args,
            status,
            output,
            is_error,
            ..
        } => {
            out.push(kv("ツール", name, k));
            out.push(kv("要約", &tool_summary(name, args), k));
            out.push(kv("状態", status.label(), k));
            if *is_error {
                out.push(
                    text(truncate(output, 2_000))
                        .font(k.ty.mono)
                        .color(k.c.danger.fg)
                        .w_full()
                        .selectable(true),
                );
            }
        }
        ItemKind::Proxy { info } => out.extend(observer_detail(info, k)),
        ItemKind::Guard { info } => out.extend(guard_detail(info, k)),
        ItemKind::User {
            text: body, steer, ..
        } => {
            out.push(kv("種別", if *steer { "介入" } else { "発話" }, k));
            out.push(
                text(body)
                    .font(k.ty.body)
                    .color(k.c.text_base)
                    .w_full()
                    .selectable(true),
            );
        }
        ItemKind::AssistantText { text: body, .. } => {
            out.push(kv("種別", "応答", k));
            out.push(
                text(truncate(body, 2_000))
                    .font(k.ty.body)
                    .color(k.c.text_base)
                    .w_full()
                    .selectable(true),
            );
        }
        ItemKind::System { kind, text: body } => {
            out.push(kv("種別", kind, k));
            out.push(text(body).font(k.ty.small).color(k.c.text_muted).w_full());
        }
        ItemKind::NeedsHuman { info } => {
            out.push(kv("種別", "needs_human", k));
            out.push(
                text(&info.summary)
                    .font(k.ty.body)
                    .color(k.c.text_base)
                    .w_full(),
            );
        }
        ItemKind::Thinking { text: body, .. } => {
            out.push(
                text(truncate(body, 2_000))
                    .font(k.ty.small)
                    .color(k.c.text_muted)
                    .w_full(),
            );
        }
        ItemKind::Error { text: body } => {
            out.push(text(body).font(k.ty.small).color(k.c.danger.fg).w_full());
        }
    }
    let _ = state;
    out
}

fn observer_detail(info: &ProxyInfo, k: &Kit) -> Vec<El> {
    let mut out = vec![
        kv("判定", &info.decision, k),
        kv("hook", info.hook.as_deref().unwrap_or("—"), k),
        kv("stage", &info.stage.to_string(), k),
        kv("mode", &info.mode, k),
    ];
    if let Some(duration) = info.duration_ms {
        out.push(kv("所要", &format!("{duration} ms"), k));
    }
    if let Some(target) = &info.target_event_id {
        out.push(kv_mono("対象", &event_label(target), k));
    }
    if let Some(error) = &info.error {
        out.push(text(error).font(k.ty.small).color(k.c.warning.fg).w_full());
    }
    if let Some(summary) = &info.summary {
        out.push(text(summary).font(k.ty.body).color(k.c.text_base).w_full());
    }
    if let Some(reason) = &info.reason {
        out.push(text(reason).font(k.ty.small).color(k.c.text_muted).w_full());
    }
    if !info.unit_ids.is_empty() {
        out.push(kv("Memory", &info.unit_ids.join(", "), k));
    }
    if !info.evidence.is_empty() {
        out.push(evidence_chips(&info.evidence, k, "traj-inspector"));
    }
    out
}

fn guard_detail(info: &GuardInfo, k: &Kit) -> Vec<El> {
    let mut out = vec![
        kv_mono("イベント", &event_label(&info.event_id), k),
        kv("結果", &info.outcome, k),
        kv("action", info.action.as_deref().unwrap_or("—"), k),
        kv("ツール", &info.tool_name, k),
        kv("呼び出し", info.tool_call_id.as_deref().unwrap_or("—"), k),
    ];
    if let Some(command) = &info.command {
        out.push(kv("コマンド", command, k));
    }
    out.push(
        text(&info.detail)
            .font(k.ty.small)
            .color(k.c.text_base)
            .w_full(),
    );
    out
}

fn render_row(state: &AppState, rows: &[TrajRow], turns: &[TurnSummary], index: usize) -> El {
    let Some(row_entry) = rows.get(index) else {
        return el().h(0.0);
    };
    let k = rune_theme_opencode::kit(true);
    match *row_entry {
        TrajRow::Turn(turn) => {
            let summary = turns.get(turn as usize).cloned().unwrap_or_default();
            row()
                .key(format!("turn:{turn}"))
                .w_full()
                .pt(space::SM)
                .pb(space::XS)
                .gap(space::SM)
                .center_y()
                .child(
                    text(if turn == 0 {
                        "セッション開始".to_owned()
                    } else {
                        format!("ターン {turn}")
                    })
                    .font(k.ty.small_medium)
                    .color(k.c.text_base),
                )
                .child(
                    text(truncate(&summary.question, 70))
                        .font(k.ty.small)
                        .color(k.c.text_muted)
                        .grow(1.0)
                        .truncate(),
                )
                .child(
                    text(format!(
                        "{} · {} ツール · {} tok",
                        short_duration(summary.duration),
                        summary.steps,
                        summary.tokens
                    ))
                    .font(k.ty.small)
                    .color(k.c.text_faint),
                )
        }
        TrajRow::Item(item_index) => step_row(state, item_index),
        TrajRow::Fold { first, count } => fold_row(state, first, count),
        TrajRow::Empty => col().key("traj-empty").w_full().padding(space::LG).child(
            text("このレンズに当てはまる行はありません。")
                .font(k.ty.small)
                .color(k.c.text_faint),
        ),
    }
}

fn step_row(state: &AppState, index: usize) -> El {
    let Some(data) = state.selected_data() else {
        return el().h(0.0);
    };
    let Some(item) = data.render_item(index) else {
        return el().h(0.0);
    };
    let k = rune_theme_opencode::kit(true);
    let key = item.id.clone();
    let selected = state.traj_selected.as_deref() == Some(item.id.as_str());
    let select = {
        let key = key.clone();
        move |s: &mut AppState, tx: &mut rune::Tx| s.select_traj_row(key.clone(), tx)
    };
    match &item.kind {
        ItemKind::Tool {
            name,
            args,
            status,
            is_error,
            ..
        } => {
            let ink = if *is_error {
                k.c.danger.fg
            } else {
                k.c.text_muted
            };
            row()
                .key(key)
                .w_full()
                .h(size::ROW_CONTENT)
                .gap(space::SM)
                .center_y()
                .pl(space::GUTTER)
                .fill(if selected { k.c.pressed } else { k.c.page })
                .hover_fill(k.c.hover)
                .on_press_tx(select)
                .child(
                    text("ツール")
                        .font(k.ty.small)
                        .color(k.c.text_faint)
                        .w(52.0),
                )
                .child(text(name).font(k.ty.small_medium).color(k.c.text_base))
                .child(
                    text(tool_summary(name, args))
                        .font(k.ty.small)
                        .color(ink)
                        .grow(1.0)
                        .truncate(),
                )
                .child(
                    text(match status {
                        ToolStatus::Running => "実行中",
                        ToolStatus::Failed => "失敗",
                        _ => "",
                    })
                    .font(k.ty.small)
                    .color(ink),
                )
                .child(
                    text(local_time(&item.ts))
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                )
        }
        ItemKind::Proxy { info } => verdict_line(info, &item, selected, k, select),
        ItemKind::Guard { info } => guard_line(info, &item, selected, k, select),
        ItemKind::User {
            text: body, steer, ..
        } => row()
            .key(key)
            .w_full()
            .min_h(size::ROW_CONTENT)
            .gap(space::SM)
            .center_y()
            .pl(space::GUTTER)
            .fill(if selected { k.c.pressed } else { k.c.page })
            .hover_fill(k.c.hover)
            .on_press_tx(select)
            .child(
                text(if *steer { "介入" } else { "人間" })
                    .font(k.ty.small)
                    .color(k.c.text_faint)
                    .w(52.0),
            )
            .child(
                text(truncate(body, 120))
                    .font(k.ty.small)
                    .color(k.c.text_base)
                    .grow(1.0)
                    .truncate(),
            )
            .child(
                text(local_time(&item.ts))
                    .font(k.ty.small)
                    .color(k.c.text_faint),
            ),
        ItemKind::AssistantText { text: body, .. } => row()
            .key(key)
            .w_full()
            .min_h(size::ROW_CONTENT)
            .gap(space::SM)
            .center_y()
            .pl(space::GUTTER)
            .fill(if selected { k.c.pressed } else { k.c.page })
            .hover_fill(k.c.hover)
            .on_press_tx(select)
            .child(
                text("エージェント")
                    .font(k.ty.small)
                    .color(k.c.text_faint)
                    .w(52.0),
            )
            .child(
                text(truncate(body, 140))
                    .font(k.ty.small)
                    .color(k.c.text_base)
                    .grow(1.0)
                    .truncate(),
            )
            .child(
                text(local_time(&item.ts))
                    .font(k.ty.small)
                    .color(k.c.text_faint),
            ),
        ItemKind::System { kind, text: body } => row()
            .key(key)
            .w_full()
            .min_h(size::ROW_CONTENT)
            .gap(space::SM)
            .center_y()
            .pl(space::GUTTER)
            .hover_fill(k.c.hover)
            .on_press_tx(select)
            .child(
                text(if kind == "compaction" {
                    "文脈"
                } else {
                    "ハーネス"
                })
                .font(k.ty.small)
                .color(k.c.text_faint)
                .w(52.0),
            )
            .child(
                text(truncate(body, 140))
                    .font(k.ty.small)
                    .color(k.c.text_muted)
                    .grow(1.0)
                    .truncate(),
            ),
        ItemKind::NeedsHuman { info } => row()
            .key(key)
            .w_full()
            .min_h(size::ROW_CONTENT)
            .gap(space::SM)
            .center_y()
            .pl(space::GUTTER)
            .hover_fill(k.c.hover)
            .on_press_tx(select)
            .child(
                text("要対応")
                    .font(k.ty.small)
                    .color(k.c.warning.fg)
                    .w(52.0),
            )
            .child(
                text(truncate(&info.summary, 140))
                    .font(k.ty.small)
                    .color(k.c.warning.fg)
                    .grow(1.0)
                    .truncate(),
            ),
        ItemKind::Thinking { .. } => row()
            .key(key)
            .w_full()
            .h(size::ROW_CONTENT)
            .pl(space::GUTTER)
            .gap(space::SM)
            .center_y()
            .hover_fill(k.c.hover)
            .on_press_tx(select)
            .child(text("思考").font(k.ty.small).color(k.c.text_faint).w(52.0)),
        ItemKind::Error { text: body } => row()
            .key(key)
            .w_full()
            .min_h(size::ROW_CONTENT)
            .gap(space::SM)
            .center_y()
            .pl(space::GUTTER)
            .hover_fill(k.c.hover)
            .on_press_tx(select)
            .child(text("エラー").font(k.ty.small).color(k.c.danger.fg).w(52.0))
            .child(
                text(truncate(body, 140))
                    .font(k.ty.small)
                    .color(k.c.danger.fg)
                    .grow(1.0)
                    .truncate(),
            ),
    }
}

fn verdict_line(
    info: &ProxyInfo,
    item: &crate::model::TimelineItem,
    selected: bool,
    k: &Kit,
    select: impl Fn(&mut AppState, &mut rune::Tx) + 'static,
) -> El {
    let failed = info.error.is_some();
    let ink = if failed || info.decision == "needs_human" {
        k.c.warning.fg
    } else {
        k.c.text_muted
    };
    let label = if failed {
        "判定失敗"
    } else {
        match info.decision.as_str() {
            "needs_human" => "人間に確認",
            "steer" => "介入",
            "silent" => "静観",
            _ => "判定",
        }
    };
    let body = info
        .error
        .clone()
        .or_else(|| info.summary.clone())
        .or_else(|| info.reason.clone())
        .unwrap_or_default();
    row()
        .key(item.id.clone())
        .w_full()
        .h(size::ROW_CONTENT)
        .gap(space::SM)
        .center_y()
        .pl(space::GUTTER + space::GUTTER)
        .fill(if selected { k.c.pressed } else { k.c.page })
        .hover_fill(k.c.hover)
        .on_press_tx(select)
        .child(
            text("observer")
                .font(k.ty.small)
                .color(k.c.text_faint)
                .w(52.0),
        )
        .child(text(label).font(k.ty.small).color(ink))
        .child(
            text(truncate(&body, 110))
                .font(k.ty.small)
                .color(ink)
                .grow(1.0)
                .truncate(),
        )
        .child(
            text(
                info.duration_ms
                    .map(|ms| format!("{ms} ms"))
                    .unwrap_or_default(),
            )
            .font(k.ty.small)
            .color(k.c.text_faint),
        )
}

fn guard_line(
    info: &GuardInfo,
    item: &crate::model::TimelineItem,
    selected: bool,
    k: &Kit,
    select: impl Fn(&mut AppState, &mut rune::Tx) + 'static,
) -> El {
    let blocked = info.outcome == "block";
    let ink = if blocked {
        k.c.danger.fg
    } else {
        k.c.warning.fg
    };
    row()
        .key(item.id.clone())
        .w_full()
        .h(size::ROW_CONTENT)
        .gap(space::SM)
        .center_y()
        .pl(space::GUTTER + space::GUTTER)
        .fill(if selected { k.c.pressed } else { k.c.page })
        .hover_fill(k.c.hover)
        .on_press_tx(select)
        .child(text("guard").font(k.ty.small).color(k.c.text_faint).w(52.0))
        .child(
            text(if blocked { "停止" } else { "警告" })
                .font(k.ty.small_medium)
                .color(ink),
        )
        .child(
            text(truncate(&info.detail, 110))
                .font(k.ty.small)
                .color(k.c.text_muted)
                .grow(1.0)
                .truncate(),
        )
        .child(
            text(info.mode.clone())
                .font(k.ty.small)
                .color(k.c.text_faint),
        )
}

fn fold_row(state: &AppState, first: usize, count: usize) -> El {
    let k = rune_theme_opencode::kit(true);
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
        .h(size::ROW_CONTENT)
        .gap(space::SM)
        .center_y()
        .pl(space::GUTTER)
        .hover_fill(k.c.hover)
        .on_press(move |s: &mut AppState| s.toggle_fold(first_id.clone()))
        .child(text("平凡").font(k.ty.small).color(k.c.text_faint).w(52.0))
        .child(
            text(format!("{count} ステップ（{summary}）"))
                .font(k.ty.small)
                .color(k.c.text_muted)
                .grow(1.0)
                .truncate(),
        )
        .child(text("展開").font(k.ty.small).color(k.c.text_faint))
}

/// Which rows a lens keeps. The prompt row is never one of them: it is the
/// turn's header, so hiding or repeating it would only cost a line.
fn visible(item: &ItemKind, lens: Lens) -> bool {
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
                kind == "compaction" || kind == "branch_summary" || kind == "memory_core"
            }
            ItemKind::User { .. } => true,
            ItemKind::AssistantText { .. } => true,
            ItemKind::Thinking { .. } => true,
            _ => false,
        },
    }
}

/// The trajectory rows: every turn opens with its header, then its steps in
/// order. A verdict event follows the step it judged, so it reads under it.
fn build_rows(data: &SessionData, lens: Lens) -> Vec<TrajRow> {
    let mut per_turn: Vec<(u32, Vec<TrajRow>)> = Vec::new();
    for row in data.rows(FOLD_FROM) {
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
            crate::model::SessionRow::Fold { .. } => lens == Lens::All || lens == Lens::Context,
            crate::model::SessionRow::Item(index) => data
                .render_item(index)
                .is_some_and(|item| visible(&item.kind, lens)),
        };
        if !keep {
            continue;
        }
        if let Some((_, items)) = per_turn.iter_mut().find(|(known, _)| *known == turn) {
            items.push(match row {
                crate::model::SessionRow::Fold { first, count } => TrajRow::Fold { first, count },
                crate::model::SessionRow::Item(index) => TrajRow::Item(index),
            });
        } else {
            per_turn.push((
                turn,
                vec![match row {
                    crate::model::SessionRow::Fold { first, count } => {
                        TrajRow::Fold { first, count }
                    }
                    crate::model::SessionRow::Item(index) => TrajRow::Item(index),
                }],
            ));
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
        if items.is_empty() && lens != Lens::All {
            continue;
        }
        rows.push(TrajRow::Turn(turn));
        rows.extend(items);
    }
    if lens != Lens::All && !rows.iter().any(|row| !matches!(row, TrajRow::Turn(_))) {
        rows.push(TrajRow::Empty);
    }
    rows
}
/// One summary per turn, indexed by the turn number itself, so turn 0 (what
/// happened before the first prompt) has a row like every other turn.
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
        if let Some(seconds) =
            crate::view::widgets::seconds_between(&turns[index].started_at, &item.ts)
        {
            turns[index].duration = seconds;
        }
        let totals = data.turn_totals(turn);
        if totals.total_tokens > 0 {
            turns[index].tokens = totals.total_tokens;
        }
    }
    turns
}
