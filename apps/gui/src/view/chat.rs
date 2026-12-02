//! The chat, as the design draws it: a 760-point reading column, a drag rail
//! 16 points outside each edge, one 26-point line per tool call, a folded run of
//! identical calls, a red rail under a guard stop, a dashed compaction
//! boundary, and one line of numbers under the composer.
//!
//! Nothing here invents a row: the transcript is the canonical event record, and
//! what it cannot say (a duration, a guard's reason) is read from the events
//! that carry it.

use std::rc::Rc;

use rune::{Cursor, El, Phase, ScrollSpec, col, el, row, spacer, text};
use rune_kit::{Button, ButtonVariant, Collapsible, Kit, Markdown, MarkdownStyle, TextArea};

use crate::app::AppState;
use crate::model::{ItemKind, NeedsHumanInfo, ProxyInfo, SessionRow, ToolStatus, tool_summary};
use crate::tokens::{color, measure, radius, size, space};
use crate::view::icons;
use crate::view::widgets::{Tone, badge, call_duration, evidence_chips, short_duration};

pub fn body(state: &AppState, k: &Kit) -> El {
    col()
        .key("chat")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .on_drop_files(|s: &mut AppState, files, _tx| s.attach_files(files))
        .child(transcript(state, k))
        .child(composer(state, k))
        .child(under(state, k))
}

fn transcript(state: &AppState, k: &Kit) -> El {
    let Some(data) = state.selected_data() else {
        return empty_state(state, k);
    };
    if data.loading && data.items.is_empty() && data.live_len() == 0 {
        return centered("イベント履歴を読み込んでいます…", k);
    }
    if data.items.is_empty() && data.live_len() == 0 {
        return col()
            .w_full()
            .grow(1.0)
            .min_h(0.0)
            .center()
            .gap(space::S3)
            .child(
                text("まだメッセージはありません")
                    .font(k.ty.body)
                    .color(k.c.text_muted),
            )
            .child(
                text("下のコンポーザから最初の指示を送ってください。")
                    .font(k.ty.small)
                    .color(k.c.text_faint),
            );
    }

    let rows = Rc::new(state.rows());
    let version = data.structure_version;
    let key_rows = rows.clone();
    let build_rows = rows.clone();
    // The pane is the transcript's surface, not just the 760 column: a wheel
    // over the blank beside the column scrolls the transcript, as one over the
    // column itself does. The pane holds no presses; `.hit()` is only what lets
    // a wheel chain start here and `wheel_scrolls` name where it goes.
    row()
        .key("chat-body")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .hit()
        .wheel_scrolls("chat-column")
        .justify_center()
        .child(rail(state, k, -1.0))
        .child(
            col()
                .key("chat-column")
                .w(state.chat_width)
                .min_h(0.0)
                .py(space::S5)
                .scroll(ScrollSpec::stick_bottom())
                .child(
                    col()
                        .key("chat-rows")
                        .w_full()
                        .growth(rune::GrowthSpec::default())
                        .virtual_rows(
                            rows.len(),
                            size::E,
                            move |state: &AppState, index| state.row_key(&key_rows, index).into(),
                            move |state: &AppState, index| render_row(state, &build_rows, index),
                        )
                        .virtual_rows_version(version),
                ),
        )
        .child(rail(state, k, 1.0))
}

/// The drag rail: 6 points wide, 16 points outside the column, with the 2×36
/// bar the design draws only while the pointer is on it.
fn rail(state: &AppState, k: &Kit, direction: f32) -> El {
    let _ = state;
    let side = if direction < 0.0 { "left" } else { "right" };
    col()
        .key(format!("rail-{side}"))
        .w(measure::GRIP + measure::GRIP_OFFSET * 2.0)
        .center()
        .hit()
        .hover_group()
        .cursor(Cursor::ResizeEw)
        .on_drag(move |s: &mut AppState, drag, tx| match drag.phase {
            Phase::Down => s.begin_chat_resize(),
            Phase::Move => {
                let base = s.chat_drag_base();
                s.set_chat_width(base + direction * drag.dx, tx);
            }
            Phase::Up => {}
        })
        .on_double_press(|s: &mut AppState| s.reset_chat_width())
        .child(
            col()
                .w(measure::GRIP_BAR)
                .h(measure::GRIP_BAR_LEN)
                .radius(1.0)
                .fill(k.c.text_faint)
                // The bar is the hover group's member: it draws only while the
                // pointer is on the rail, and a held drag keeps it lit.
                .group_opacity(0.0, 1.0),
        )
}

fn centered(message: &str, k: &Kit) -> El {
    col()
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .center()
        .child(text(message).font(k.ty.body).color(k.c.text_muted))
}

fn empty_state(state: &AppState, k: &Kit) -> El {
    let hint = if state.sessions.is_empty() {
        "セッションがありません"
    } else {
        "セッションを選択してください"
    };
    col()
        .key("chat-empty")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .center()
        .gap(space::S4)
        .child(text(hint).font(k.ty.body).color(k.c.text_muted))
        .child(
            Button::new("新規セッション")
                .variant(ButtonVariant::Submit)
                .on_press(|s: &mut AppState| s.open_new_session(None))
                .build(k),
        )
}

fn render_row(state: &AppState, rows: &[SessionRow], index: usize) -> El {
    let Some(entry) = rows.get(index) else {
        return el().h(0.0);
    };
    match entry {
        SessionRow::Fold { first, count } => fold_line(state, *first, *count),
        SessionRow::Item(item_index) => {
            // Only the reply being typed out grows into view; every recorded
            // row is already whole and appears as it is.
            let live = state
                .selected_data()
                .and_then(|data| data.render_item(*item_index))
                .is_some_and(|item| item.event_id.is_none());
            let row_ = render_item(state, *item_index);
            if live {
                row_.streaming(true)
            } else {
                row_.arrives_whole()
            }
        }
    }
}

fn fold_line(state: &AppState, first: usize, count: usize) -> El {
    let k = crate::view::kit();
    let k = &k;
    let Some(data) = state.selected_data() else {
        return el().h(0.0);
    };
    let Some(item) = data.items.get(first) else {
        return el().h(0.0);
    };
    // The calls of one assistant message share its timestamp, so the run's
    // length is what its calls took, not the distance between rows.
    let seconds = data
        .tools_duration(first, count)
        .map(|seconds| seconds.round() as i64)
        .unwrap_or(0);
    let first_id = item.id.clone();
    row()
        .key(format!("fold:{first_id}"))
        .w_full()
        .h(size::FOLD)
        .gap(space::S2)
        .center_y()
        .child(rune::icon(&icons::TRIANGLE_RIGHT, 8.0).color(k.c.text_faint))
        .child(
            text(format!(
                "ほか {count} 件のツール呼び出し · {}",
                short_duration(seconds)
            ))
            .font(k.ty.small)
            .color(k.c.text_faint),
        )
        .on_press(move |s: &mut AppState| s.toggle_fold(first_id.clone()))
}

fn render_item(state: &AppState, index: usize) -> El {
    let Some(data) = state.selected_data() else {
        return el();
    };
    let Some(item) = data.render_item(index) else {
        return el();
    };
    let k = crate::view::kit();
    let k = &k;
    let key = item.id.clone();
    match &item.kind {
        ItemKind::User {
            text: body,
            steer,
            pending,
        } => {
            let mut bubble = col()
                .key(format!("{key}:card"))
                .w_fit()
                .max_w(state.chat_width * 0.78)
                .py(space::S3)
                .px(space::S4)
                .gap(space::S1)
                .radius(radius::R2)
                .fill(if *steer { k.c.warning.bg } else { k.c.layer_03 })
                .border_sides(
                    [0.0, 0.0, 0.0, if *steer { 2.0 } else { 0.0 }],
                    k.c.warning.fg,
                )
                .children(pending.then(|| text("送信中…").font(k.ty.small).color(k.c.text_faint)))
                .child(
                    text(body)
                        .font(k.ty.ui.lh(size::KV_LINE))
                        .color(k.c.text_base)
                        .wrap_anywhere(),
                );
            bubble = bubble.key(format!("{key}:bubble"));
            // `.u { margin-bottom: 16px }`; virtual rows are measured by their
            // own box, so the gap is padding.
            row()
                .key(key)
                .w_full()
                .pb(space::S5)
                .justify_end()
                .child(bubble)
        }
        ItemKind::AssistantText {
            text: body,
            streaming,
        } => col().key(key).w_full().pb(space::S3).child(
            // The drawing's `.a p`: the body's 13/20 type, 8 between
            // paragraphs, and the tool lines follow right under it.
            Markdown::new(body.as_str())
                .streaming(*streaming)
                .selectable(true)
                .style(
                    MarkdownStyle::from_kit(k)
                        .body_font(k.ty.ui.lh(size::KV_LINE))
                        .paragraph_margin(0.0, space::S3),
                )
                .build(k),
        ),
        ItemKind::Thinking {
            text: body,
            redacted,
        } => {
            let open = state.is_thinking_open(&item.id);
            let title = if *redacted {
                "思考（非公開）".to_owned()
            } else {
                format!("思考 · {} 文字", body.chars().count())
            };
            col().key(key).w_full().mb(space::S3).child(
                Collapsible::new(title, open)
                    .ghost()
                    .arrow_always()
                    .on_toggle({
                        let id = item.id.clone();
                        move |s: &mut AppState| s.toggle_thinking(id.clone())
                    })
                    .child(
                        text(body)
                            .font(k.ty.body)
                            .color(k.c.text_muted)
                            .w_full()
                            .wrap_anywhere(),
                    )
                    .build(k),
            )
        }
        ItemKind::Tool {
            tool_call_id,
            name,
            args,
            status,
            output,
            is_error,
        } => tool_line(
            state,
            index,
            &item,
            tool_call_id,
            name,
            args,
            *status,
            output,
            *is_error,
            k,
        ),
        ItemKind::Proxy { info } => observer_line(state, info, &item, k),
        ItemKind::Guard { info } => {
            // A decision about a tool call is drawn on that call (the badge and
            // the red rail); only a decision with no call to hang from is a row.
            if info.tool_call_id.is_some() {
                el().key(item.id.clone()).h(0.0)
            } else {
                guard_line(info, &item, k)
            }
        }
        ItemKind::NeedsHuman { info, .. } => needs_human_card(state, info, &item, k),
        ItemKind::System { kind, text: body } => system_row(state, kind, body, &item, k),
        ItemKind::Error { text: body } => col()
            .key(item.id.clone())
            .w_full()
            .mb(space::S3)
            .padding(space::S3)
            .gap(space::S1)
            .radius(radius::R1)
            .border_sides([0.0, 0.0, 0.0, 2.0], k.c.danger.fg)
            .fill(color::guard_fill())
            .child(
                text(body)
                    .font(k.ty.small)
                    .color(color::failure_text())
                    .w_full()
                    .wrap_anywhere(),
            ),
    }
}

/// A tool call as one 26-point line: what it was, what it was about, and — when
/// it did not finish — how it ended.
#[allow(clippy::too_many_arguments)]
fn tool_line(
    state: &AppState,
    index: usize,
    item: &crate::model::TimelineItem,
    tool_call_id: &str,
    name: &str,
    args: &serde_json::Value,
    status: ToolStatus,
    output: &str,
    is_error: bool,
    k: &Kit,
) -> El {
    let open = state.is_tool_open(&item.id);
    // The guard verdict about this call is what the badge on the line says.
    let guard = state
        .selected_data()
        .and_then(|data| data.guard_for(tool_call_id, item.event_id.as_deref()));
    let summary = tool_summary(name, args);
    let key = item.id.clone();
    let mut line = row()
        .key(item.id.clone())
        .w_full()
        .min_h(size::E)
        .gap(space::S3)
        .center_y()
        .child(rune::icon(&icons::TRIANGLE_RIGHT, 8.0).color(k.c.text_faint))
        .child(text(name).font(k.ty.mono).color(if is_error {
            color::failure_text()
        } else {
            k.c.text_base
        }))
        .child(
            text(summary)
                .font(k.ty.small)
                .color(if is_error {
                    color::failure_text()
                } else {
                    k.c.text_muted
                })
                .grow(1.0)
                .truncate(),
        );
    // The drawing's right column is how long the call took; the call's clock
    // is in the trajectory.
    // A call the guard stopped never ran; the wait until its refusal is not a
    // duration.
    if guard.is_none()
        && let Some(seconds) = state
            .selected_data()
            .and_then(|data| data.tool_duration(index))
    {
        line = line.child(
            text(call_duration(seconds))
                .font(k.ty.small)
                .color(k.c.text_faint),
        );
    }
    if status == ToolStatus::Running {
        line = line.child(crate::view::widgets::spinner(k));
    }
    if let Some(guard) = &guard {
        line = line.child(badge("guard で停止", Tone::Error, k));
        let _ = &guard.detail;
    } else if is_error {
        line = line.child(badge("失敗", Tone::Error, k));
    }
    let mut block = col().w_full().child(line.on_press({
        let key = key.clone();
        move |s: &mut AppState| s.toggle_tool(key.clone())
    }));
    // The guard's reason sits under the line it stopped, as a red rail.
    if let Some(guard) = &guard {
        // The drawing's `.gb`: 12/20 body ink on the guard fill, a 2pt red
        // rail, 4×8 padding, 2 above and 8 below, 12 in; the action in mono.
        let action = guard
            .action
            .clone()
            .unwrap_or_else(|| guard.tool_name.clone());
        let line = |value: String, font: rune::TextStyle| {
            text(value)
                .font(font.lh(size::KV_LINE))
                .color(k.c.text_base)
        };
        let rail = row()
            .grow(1.0)
            .min_w(0.0)
            .radius(radius::R1)
            .border_sides([0.0, 0.0, 0.0, 2.0], k.c.danger.fg)
            .fill(color::guard_fill())
            .py(space::S2)
            .px(space::S3)
            .child(line("guard: ".to_owned(), k.ty.text_xsmall))
            .child(line(action, k.ty.mono))
            .child(
                line(
                    format!(" は{}（{}）", guard.detail, guard.mode),
                    k.ty.text_xsmall,
                )
                .grow(1.0)
                .wrap_anywhere(),
            );
        block = block.child(
            row()
                .w_full()
                .pt(space::S1)
                .pb(space::S3)
                .pl(space::S4)
                .child(rail),
        );
    }
    if open {
        let args_text = serde_json::to_string_pretty(args).unwrap_or_else(|_| args.to_string());
        block = block.child(
            text(args_text)
                .font(k.ty.mono)
                .color(k.c.text_muted)
                .w_full()
                .wrap_anywhere()
                .pl(space::S4)
                .pb(space::S2),
        );
        if !output.is_empty() {
            block = block.child(
                text(output.to_owned())
                    .font(k.ty.mono)
                    .color(if is_error {
                        color::failure_text()
                    } else {
                        k.c.text_base
                    })
                    .w_full()
                    .wrap_anywhere()
                    .pl(space::S4)
                    .pb(space::S2),
            );
        }
    }
    block
}

/// One observer judgment. A failure is said where it happened; a silent one is
/// hidden unless the person asked for it.
fn observer_line(
    state: &AppState,
    info: &ProxyInfo,
    item: &crate::model::TimelineItem,
    k: &Kit,
) -> El {
    if info.decision == "silent" && !state.show_silent {
        return el().key(item.id.clone()).h(0.0);
    }
    let failed = info.error.is_some();
    let ink = if failed {
        color::failure_text()
    } else if info.decision == "needs_human" {
        k.c.warning.fg
    } else {
        k.c.text_muted
    };
    let body = info
        .error
        .clone()
        .or_else(|| info.summary.clone())
        .or_else(|| info.reason.clone())
        .unwrap_or_default();
    let mut block = col()
        .key(item.id.clone())
        .w_full()
        .pl(space::S4)
        .gap(space::S1)
        .mb(space::S2)
        .child(
            row()
                .w_full()
                .min_h(size::E)
                .gap(space::S3)
                .center_y()
                .child(text("observer").font(k.ty.small).color(if failed {
                    color::failure_ink()
                } else {
                    color::observer()
                }))
                .child(
                    text(body)
                        .font(k.ty.small)
                        .color(ink)
                        .grow(1.0)
                        .wrap_anywhere(),
                )
                .child(
                    text(info.mode.clone())
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                ),
        );
    if !info.evidence.is_empty() {
        block = block.child(evidence_chips(&info.evidence, k, &item.id));
    }
    if !info.unit_ids.is_empty() {
        block = block.child(
            text(format!("Memory: {}", info.unit_ids.join(", ")))
                .font(k.ty.small)
                .color(k.c.text_faint),
        );
    }
    if failed {
        block = block.child(badge("判定失敗", Tone::ObserverFailed, k));
    }
    if !info.options.is_empty() {
        block = block.child(crate::view::widgets::option_buttons(
            &info.options,
            &format!("{}:proxy-option", item.id),
            48,
            space::S2,
            k,
        ));
    }
    block
}

/// A guard verdict that did not stop a call (a warning, or a shadow block).
fn guard_line(info: &crate::model::GuardInfo, item: &crate::model::TimelineItem, k: &Kit) -> El {
    let blocked = info.outcome == "block";
    row()
        .key(item.id.clone())
        .w_full()
        .min_h(size::E)
        .pl(space::S4)
        .gap(space::S3)
        .center_y()
        .child(text("guard").font(k.ty.small).color(k.c.danger.fg))
        .child(
            text(format!(
                "{} · {}",
                if blocked { "停止" } else { "警告" },
                info.detail
            ))
            .font(k.ty.small)
            .color(color::failure_text())
            .grow(1.0)
            .wrap_anywhere(),
        )
        .child(
            text(info.mode.clone())
                .font(k.ty.small)
                .color(k.c.text_faint),
        )
}

fn needs_human_card(
    state: &AppState,
    info: &NeedsHumanInfo,
    item: &crate::model::TimelineItem,
    k: &Kit,
) -> El {
    if info.event_id.is_some()
        && state
            .selected_data()
            .and_then(|data| data.banner.as_ref())
            .and_then(|banner| banner.event_id.as_ref())
            == info.event_id.as_ref()
    {
        return el().key(item.id.clone()).h(0.0);
    }
    let mut card = col()
        .key(item.id.clone())
        .w_full()
        .padding(space::S3)
        .mb(space::S3)
        .gap(space::S2)
        .radius(radius::R1)
        .fill(k.c.warning.bg)
        .border_sides([0.0, 0.0, 0.0, 2.0], k.c.warning.fg)
        .child(
            row()
                .w_full()
                .gap(space::S3)
                .center_y()
                .child(badge("needs_human", Tone::Warn, k))
                .child(
                    text(info.summary.clone())
                        .font(k.ty.small)
                        .color(k.c.text_base)
                        .grow(1.0)
                        .wrap_anywhere(),
                ),
        );
    if !info.unit_ids.is_empty() {
        card = card.child(
            text(format!("Memory: {}", info.unit_ids.join(", ")))
                .font(k.ty.small)
                .color(k.c.text_faint),
        );
    }
    if !info.options.is_empty() {
        card = card.child(crate::view::widgets::option_buttons(
            &info.options,
            &format!("{}:option", item.id),
            56,
            space::S2,
            k,
        ));
    }
    card
}

/// Compaction and branch boundaries are separators, not cards: the record marks
/// a cut in the context, and the transcript shows the cut.
fn system_row(
    state: &AppState,
    kind: &str,
    body: &str,
    item: &crate::model::TimelineItem,
    k: &Kit,
) -> El {
    if kind == "memory_core" || kind == "hidden_record" {
        // A record the plugin marked as not-for-display still shaped the turn,
        // so the transcript says it happened instead of leaving a gap.
        return row()
            .key(item.id.clone())
            .w_full()
            .min_h(size::E)
            .gap(space::S3)
            .center_y()
            .child(
                text(if kind == "memory_core" {
                    "ハーネス"
                } else {
                    "記録"
                })
                .font(k.ty.small)
                .color(k.c.text_faint)
                .w(measure::WHO),
            )
            .child(
                text(body.to_owned())
                    .font(k.ty.small)
                    .color(k.c.text_faint)
                    .grow(1.0)
                    .wrap_anywhere(),
            );
    }
    if kind == "compaction" || kind == "branch_summary" {
        let name = if kind == "compaction" {
            "compaction"
        } else {
            "branch summary"
        };
        // The drawing's `.comp { margin: 16px 0 }` on a 20pt line. Virtual
        // rows are measured by their own box, so the margins are padding; the
        // one above collapses with the 8 the row before already leaves.
        // A summary is as long as the context it replaced: the line names it,
        // and a press opens it whole in the trajectory's inspector.
        let summary = body.split_whitespace().collect::<Vec<_>>().join(" ");
        let key = crate::view::trajectory::boundary_key(&item.id);
        let line = row()
            .key(format!("{}:open", item.id))
            .role("button")
            .on_press_tx(move |s: &mut AppState, tx| s.open_row_in_trajectory(key.clone(), tx))
            .w_full()
            .h(size::KV_LINE)
            .gap(space::S3)
            .center_y()
            .child(dashed_rule(k))
            .child(
                text(format!("{name} · {summary}"))
                    .font(k.ty.small)
                    .color(k.c.text_faint)
                    .shrink()
                    .min_w(0.0)
                    .max_w(state.chat_width * 0.6)
                    .truncate(),
            )
            .child(text("· 要約を表示").font(k.ty.small).color(k.c.text_faint))
            .child(dashed_rule(k));
        return col()
            .key(item.id.clone())
            .w_full()
            .pt(space::S5 - space::S3)
            .pb(space::S5)
            .child(line);
    }
    row()
        .key(item.id.clone())
        .w_full()
        .min_h(size::E)
        .justify_center()
        .child(text(body).font(k.ty.small).color(k.c.text_faint).w_full())
}

/// The drawing's `.comp::before/::after`: a 1pt dashed top border.
fn dashed_rule(k: &Kit) -> El {
    el().grow(1.0)
        .h(1.0)
        .border_sides([size::HAIRLINE, 0.0, 0.0, 0.0], k.c.border_base)
        .border_dash(3.0, 3.0)
}

fn composer(state: &AppState, k: &Kit) -> El {
    let Some(data) = state.selected_data() else {
        return el().h(0.0);
    };
    let running = data.is_running();
    let closed = data.closed;
    let can_send = !closed && state.ws_ready();
    let button = if running {
        Button::new("停止")
            .variant(ButtonVariant::Danger)
            .on_press(|s: &mut AppState| s.cancel_turn())
            .build(k)
    } else {
        // The drawing's `.send`: a 26pt accent circle with a white arrow. It
        // stays the same shape when there is nothing to send, only dimmer; a
        // session that can take nothing at all greys it out.
        let enabled = can_send && !state.draft.text.trim().is_empty();
        row()
            .key("send")
            .role("button")
            .label("送信")
            .w(26.0)
            .h(26.0)
            .center()
            .radius(13.0)
            .fill(if can_send {
                k.c.bg_accent
            } else {
                k.c.border_base
            })
            .opacity(if enabled || !can_send { 1.0 } else { 0.85 })
            .hit()
            .disabled(!enabled)
            .on_press_tx(|s: &mut AppState, tx| s.send_current(tx))
            .child(rune::icon(&icons::ARROW_UP, 14.0).color(k.c.text_contrast))
    };
    let placeholder = if closed {
        "このセッションは終了済みです"
    } else if running {
        "実行中です。追加の指示は介入として送られます"
    } else {
        "指示を入力…"
    };
    // The model the session runs on. Pressing it opens the picker; the list
    // comes from the owning node's `_hub/nodes.models`, and a switch rides the
    // standard `session/set_config_option`. While a turn runs, the node would
    // refuse it, so the picker does not open.
    let model = data
        .model
        .clone()
        .unwrap_or_else(|| "モデル不明".to_owned());
    let session_id = data.summary.session_id.clone();
    let picker_open = state.model_picker_open.as_deref() == Some(session_id.as_str());
    let model_button = row()
        .key("model-picker-button")
        .role("button")
        .label("モデルを選択")
        .gap(space::S1)
        .center_y()
        .hit()
        .disabled(running || closed || !state.ws_ready())
        .on_press(move |s: &mut AppState| {
            // Toggle; reopening for the same session re-fetches the list, so a
            // credential added meanwhile shows without a restart.
            if s.model_picker_open.as_deref() == Some(session_id.as_str()) {
                s.model_picker_open = None;
            } else {
                s.model_picker_open = Some(session_id.clone());
                if let Some(node_id) = s.model_picker_node() {
                    s.request_node_models(node_id);
                }
            }
        })
        .child(text(model.clone()).font(k.ty.small).color(k.c.text_muted))
        .child(rune::icon(&icons::CHEVRON_DOWN, 10.0).color(k.c.text_muted));

    let mut box_ = col()
        .key("composer")
        .w(state.chat_width)
        // ox-sizing: border-box with a 1pt border: the padding sits inside it.
        .py(space::S3 + size::HAIRLINE)
        .px(space::S4 + size::HAIRLINE)
        .gap(0.0)
        .radius(radius::R2)
        .fill(k.c.layer_01)
        .border(size::HAIRLINE, k.c.border_base)
        .on_drop_files(|s: &mut AppState, files, _tx| s.attach_files(files))
        .on_key_preview(AppState::slash_key)
        .child(
            TextArea::new(&state.draft)
                .plain()
                .auto_grow(1, 8)
                .width(None)
                .label("Message")
                .placeholder(placeholder)
                .on_edit(|s: &mut AppState| &mut s.draft)
                .on_input_paste(|s: &mut AppState, content, _tx| s.paste_clipboard(content))
                .read_only(closed)
                .on_submit(|s: &mut AppState, tx| s.send_current(tx))
                .build(k)
                .key("composer-input")
                // The drawing's .ph is a 40pt field above the bar.
                .min_h(40.0),
        )
        .child(crate::view::composer::attachment_row(state, k))
        .child(
            row()
                .w_full()
                .h(26.0)
                .gap(space::S3)
                .center_y()
                .child(crate::view::composer::attach_button(state, k))
                .child(model_button)
                .child(spacer())
                .child(crate::view::composer::voice_button(state, k))
                .child(button),
        );
    if picker_open {
        box_ = box_.child(crate::view::composer::chat_model_list(state, k));
    }
    // A send that could not go says why right under the box it came from,
    // and when the Hub could not pick a node to resume on, offers the ones
    // that are online.
    let mut column = col().w(state.chat_width).gap(space::S2);
    if let Some(menu) = crate::view::composer::slash_menu(state, k) {
        column = column.child(menu);
    }
    column = column.child(box_);
    if let Some(line) = crate::view::composer::voice_status_line(state, k) {
        column = column.child(line);
    }
    if let Some(error) = &state.composer_error {
        let mut line = row()
            .key("composer-error")
            .w_full()
            .gap(space::S3)
            .center_y()
            .flex_wrap()
            .child(
                text(error)
                    .font(k.ty.small)
                    .color(k.c.danger.fg)
                    .wrap_anywhere(),
            );
        if state.resume_needs_node {
            if !state.nodes.iter().any(|node| node.online) {
                line = line.child(
                    text("オンラインのノードがありません。pi-node を起動すると、ここで選べます。")
                        .font(k.ty.small)
                        .color(k.c.text_muted),
                );
            }
            for node in state.nodes.iter().filter(|node| node.online) {
                let node_id = node.node_id.clone();
                line = line.child(
                    Button::new(format!("{node_id} で再開"))
                        .variant(ButtonVariant::Neutral)
                        .on_press_tx(move |s: &mut AppState, tx| {
                            s.resume_selected_on(node_id.clone(), tx)
                        })
                        .build(k),
                );
            }
        }
        column = column.child(line);
    }
    if let Some(notice) = &state.composer_notice {
        column = column.child(
            row().key("composer-notice").w_full().px(space::S2).child(
                text(notice)
                    .font(k.ty.small)
                    .color(k.c.text_muted)
                    .wrap_anywhere(),
            ),
        );
    }
    row().w_full().px(space::S5).justify_center().child(column)
}

/// One line of numbers under the composer, as the design draws it: turns and
/// steps, tokens and cache, cost.
fn under(state: &AppState, k: &Kit) -> El {
    let Some(data) = state.selected_data() else {
        return el().h(0.0);
    };
    let stats = data.stats();
    let turns = stats.usage.turns.max(data.turn as u64);
    row()
        .key("chat-under")
        .w_full()
        // .under: one 20pt line (the body's), 4 above and 8 below, items 12 apart.
        .h(size::KV_LINE)
        .mt(space::S2)
        .mb(space::S3)
        .center_y()
        .justify_center()
        .gap(space::S4)
        .child(
            text(format!("{turns} ターン · {} ステップ", stats.steps))
                .font(k.ty.small)
                .color(k.c.text_faint),
        )
        .child(if stats.usage.total_tokens > 0 {
            text(format!(
                "{} tok · キャッシュ {}%",
                stats.usage.short_tokens(),
                stats.usage.cache_share()
            ))
            .font(k.ty.small)
            .color(k.c.text_faint)
        } else {
            el().w(0.0).h(0.0)
        })
        .child(if stats.usage.total_tokens > 0 {
            text(stats.usage.cost())
                .font(k.ty.small)
                .color(k.c.text_faint)
        } else {
            el().w(0.0).h(0.0)
        })
}
