//! The chat screen: the conversation as a reading column, the composer, and one
//! line of numbers under it.
//!
//! The column is a measure, not the window: text wider than about eighty
//! characters is hard to read, so the column keeps a fixed width and the rails
//! on either side of it are the handles that change it. A run of plain tool
//! calls folds into one row, which is what keeps a turn about its decisions
//! instead of its keystrokes.

use std::rc::Rc;

use rune::{Cursor, El, Phase, ScrollSpec, col, el, row, spacer, text};
use rune_kit::{Button, ButtonVariant, Collapsible, Kit, Markdown, TextArea};

use crate::app::AppState;
use crate::model::{
    ItemKind, NeedsHumanInfo, ProxyInfo, SessionRow, ToolStatus, tool_summary, truncate,
};
use crate::tokens::{measure, size, space};
use crate::view::widgets::{event_label, evidence_chips, relative_time, short_duration};

/// How many identical tool calls in a row are worth reading one by one.
pub const FOLD_FROM: usize = 6;

pub fn body(state: &AppState, k: &Kit) -> El {
    col()
        .key("chat")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .child(transcript(state, k))
        .child(composer(state, k))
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
            .gap(space::SM)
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
    row()
        .key("chat-body")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .justify_center()
        .child(rail(state, k, -1.0))
        .child(
            col()
                .key("chat-column")
                .w(state.chat_width)
                .min_h(0.0)
                .scroll(ScrollSpec::stick_bottom())
                .child(
                    col()
                        .key("chat-rows")
                        .w_full()
                        .growth(rune::GrowthSpec::default())
                        .virtual_rows(
                            rows.len(),
                            size::ROW_CONTENT * 2.0,
                            move |state: &AppState, index| state.row_key(&key_rows, index).into(),
                            move |state: &AppState, index| render_row(state, &build_rows, index),
                        )
                        .virtual_rows_version(version),
                ),
        )
        .child(rail(state, k, 1.0))
}

fn rail(state: &AppState, k: &Kit, direction: f32) -> El {
    let _ = state;
    el().key(if direction < 0.0 {
        "rail-left"
    } else {
        "rail-right"
    })
    .w(size::RAIL)
    .hit()
    .cursor(Cursor::ResizeEw)
    .on_drag(move |s: &mut AppState, drag, tx| match drag.phase {
        Phase::Down => s.begin_chat_resize(),
        Phase::Move => {
            let base = s.chat_drag_base();
            s.set_chat_width(base + direction * drag.dx, tx);
        }
        Phase::Up => {}
    })
    .on_double_press(|s: &mut AppState| {
        s.reset_chat_width();
    })
    .hover_fill(k.c.hover)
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
        .gap(space::MD)
        .child(text(hint).font(k.ty.body).color(k.c.text_muted))
        .child(
            Button::new("新規セッション")
                .variant(ButtonVariant::Submit)
                .on_press(|s: &mut AppState| s.open_new_session())
                .build(k),
        )
}

fn render_row(state: &AppState, rows: &[SessionRow], index: usize) -> El {
    let Some(entry) = rows.get(index) else {
        return el().h(0.0);
    };
    match entry {
        SessionRow::Fold { first, count } => fold_row(state, *first, *count),
        SessionRow::Item(item_index) => render_item(state, *item_index),
    }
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
    let seconds = data
        .items
        .get(first + count)
        .and_then(|next| crate::view::widgets::seconds_between(&item.ts, &next.ts))
        .unwrap_or(0);
    let first_id = item.id.clone();
    row()
        .key(format!("fold:{first_id}"))
        .w_full()
        .h(size::ROW_CONTENT)
        .gap(space::SM)
        .center_y()
        .child(text("›").font(k.ty.small).color(k.c.text_faint))
        .child(
            text(format!("ほか {count} 件のツール呼び出し · {summary}"))
                .font(k.ty.small)
                .color(k.c.text_muted)
                .grow(1.0)
                .truncate(),
        )
        .child(
            text(short_duration(seconds))
                .font(k.ty.small)
                .color(k.c.text_faint),
        )
        .radius(k.radius.xs)
        .hover_fill(k.c.hover)
        .on_press(move |s: &mut AppState| s.toggle_fold(first_id.clone()))
}

fn render_item(state: &AppState, index: usize) -> El {
    let Some(data) = state.selected_data() else {
        return el();
    };
    let Some(item) = data.render_item(index) else {
        return el();
    };
    let k = rune_theme_opencode::kit(true);
    let key = item.id.clone();
    match &item.kind {
        ItemKind::User {
            text: body,
            steer,
            pending,
        } => {
            let mut bubble = col()
                .key(format!("{key}:bubble"))
                .w_full()
                .padding(space::MD)
                .gap(space::XS)
                .radius(k.radius.lg)
                .fill(if *steer { k.c.warning.bg } else { k.c.layer_02 })
                .border(
                    if *steer { 1.0 } else { size::HAIRLINE },
                    if *steer {
                        k.c.warning.border
                    } else {
                        k.c.border_base
                    },
                )
                .child(
                    row()
                        .gap(space::SM)
                        .center_y()
                        .child(
                            text(if *steer { "介入" } else { "あなた" })
                                .font(k.ty.small_medium)
                                .color(if *steer {
                                    k.c.warning.fg
                                } else {
                                    k.c.text_muted
                                }),
                        )
                        .child(if *pending {
                            text("送信中…").font(k.ty.small).color(k.c.text_faint)
                        } else {
                            el().w(0.0).h(0.0)
                        }),
                )
                .child(
                    text(body)
                        .font(k.ty.body)
                        .color(k.c.text_base)
                        .w_full()
                        .wrap_anywhere(),
                );
            bubble = bubble.key(format!("{key}:card"));
            row()
                .key(key)
                .w_full()
                .pb(space::MD)
                .justify_end()
                .child(bubble)
        }
        ItemKind::AssistantText {
            text: body,
            streaming,
        } => col().key(key).w_full().pb(space::LG).child(
            Markdown::new(body.as_str())
                .streaming(*streaming)
                .selectable(true)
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
                .build(k)
                .key(item.id.clone())
        }
        ItemKind::Tool {
            tool_call_id: _,
            name,
            args,
            status,
            output,
            is_error,
        } => tool_row(state, &item, name, args, *status, output, *is_error, k),
        ItemKind::Proxy { info } => observer_row(state, info, &item, k),
        ItemKind::Guard { info } => guard_row(info, &item, k),
        ItemKind::NeedsHuman { info, .. } => needs_human_card(state, info, &item, k),
        ItemKind::System { kind, text: body } => system_row(kind, body, &item, k),
        ItemKind::Error { text: body } => col()
            .key(item.id.clone())
            .w_full()
            .pb(space::MD)
            .padding(space::MD)
            .gap(space::XS)
            .radius(k.radius.md)
            .fill(k.c.danger.bg)
            .border(size::HAIRLINE, k.c.danger.border)
            .child(text("Error").font(k.ty.small_medium).color(k.c.danger.fg))
            .child(
                text(body)
                    .font(k.ty.small)
                    .color(k.c.text_base)
                    .w_full()
                    .wrap_anywhere(),
            ),
    }
}

/// A tool call as one line: what it was, what it was about, how it ended.
#[allow(clippy::too_many_arguments)]
fn tool_row(
    state: &AppState,
    item: &crate::model::TimelineItem,
    name: &str,
    args: &serde_json::Value,
    status: ToolStatus,
    output: &str,
    is_error: bool,
    k: &Kit,
) -> El {
    let open = state.is_tool_open(&item.id);
    let ink = if is_error {
        k.c.danger.fg
    } else {
        k.c.text_muted
    };
    let summary = tool_summary(name, args);
    let key = item.id.clone();
    let mut line = row()
        .key(item.id.clone())
        .w_full()
        .min_h(size::ROW_CONTENT)
        .gap(space::SM)
        .center_y()
        .child(text("›").font(k.ty.small).color(k.c.text_faint))
        .child(text(name).font(k.ty.small_medium).color(if is_error {
            k.c.danger.fg
        } else {
            k.c.text_base
        }))
        .child(
            text(if summary.is_empty() {
                String::new()
            } else {
                summary
            })
            .font(k.ty.small)
            .color(ink)
            .grow(1.0)
            .truncate(),
        );
    if status == ToolStatus::Running {
        line = line.child(
            rune_kit::Spinner::new()
                .size(10.0)
                .color(k.c.text_accent)
                .build(k),
        );
    } else if is_error {
        line = line.child(text("失敗").font(k.ty.small).color(k.c.danger.fg));
    }
    line = line.child(
        text(if open { "閉じる" } else { "詳細" })
            .font(k.ty.small)
            .color(k.c.text_faint),
    );
    let mut body = col().w_full().child(
        line.radius(k.radius.xs)
            .on_press({
                let key = key.clone();
                move |s: &mut AppState| s.toggle_tool(key.clone())
            })
            .hover_fill(k.c.hover),
    );
    if open {
        let args_text = serde_json::to_string_pretty(args).unwrap_or_else(|_| args.to_string());
        body = body.child(
            text(truncate(&args_text, 4000))
                .font(k.ty.mono)
                .color(k.c.text_muted)
                .w_full()
                .wrap_anywhere()
                .pl(space::GUTTER),
        );
        if !output.is_empty() {
            body = body.child(
                text(truncate(output, 16_000))
                    .font(k.ty.mono)
                    .color(if is_error {
                        k.c.danger.fg
                    } else {
                        k.c.text_base
                    })
                    .w_full()
                    .wrap_anywhere()
                    .pl(space::GUTTER),
            );
        }
    }
    body.pb(space::XS)
}

/// One observer judgment, hung under the step it judged.
fn observer_row(
    state: &AppState,
    info: &ProxyInfo,
    item: &crate::model::TimelineItem,
    k: &Kit,
) -> El {
    if info.decision == "silent" && !state.show_silent {
        return el().key(item.id.clone()).h(0.0);
    }
    let failed = info.error.is_some();
    let ink = if failed || info.decision == "needs_human" {
        k.c.warning.fg
    } else {
        k.c.text_muted
    };
    let label = if failed {
        "observer · 判定失敗"
    } else {
        match info.decision.as_str() {
            "needs_human" => "observer · 人間に確認",
            "steer" => "observer · 介入",
            "silent" => "observer · 静観",
            _ => "observer · 判定",
        }
    };
    let body = if let Some(error) = &info.error {
        error.clone()
    } else if let Some(summary) = &info.summary {
        summary.clone()
    } else if let Some(reason) = &info.reason {
        reason.clone()
    } else {
        String::new()
    };
    let mut line = row()
        .key(item.id.clone())
        .w_full()
        .min_h(size::ROW_CONTENT)
        .gap(space::SM)
        .center_y()
        .pl(space::GUTTER)
        .child(text("∘").font(k.ty.small).color(k.c.text_faint))
        .child(text(label).font(k.ty.small).color(ink))
        .child(
            text(truncate(&body, 120))
                .font(k.ty.small)
                .color(if failed {
                    k.c.warning.fg
                } else {
                    k.c.text_muted
                })
                .grow(1.0)
                .truncate(),
        );
    if let Some(model) = info.hook.as_ref() {
        line = line.child(
            text(truncate(model, 24))
                .font(k.ty.small)
                .color(k.c.text_faint),
        );
    }
    let mut card = col().w_full().child(line);
    if !info.evidence.is_empty() {
        card = card.child(
            col()
                .w_full()
                .pl(space::GUTTER + space::GUTTER)
                .child(evidence_chips(&info.evidence, k, &item.id)),
        );
    }
    if let Some(suppressed) = &info.suppressed {
        card = card.child(
            text(format!("抑制: {suppressed}"))
                .font(k.ty.small)
                .color(k.c.text_faint)
                .pl(space::GUTTER + space::GUTTER),
        );
    }
    if !info.options.is_empty() {
        let mut options = row()
            .w_full()
            .gap(space::XS)
            .flex_wrap()
            .pl(space::GUTTER + space::GUTTER);
        for (index, option) in info.options.iter().enumerate() {
            let option = option.clone();
            options = options.child(
                Button::new(truncate(option.as_str(), 48))
                    .variant(ButtonVariant::Outline)
                    .on_press(move |s: &mut AppState| s.insert_composer_text(&option))
                    .build(k)
                    .key(format!("{}:proxy-option:{index}", item.id)),
            );
        }
        card = card.child(options);
    }
    if !info.unit_ids.is_empty() {
        card = card.child(
            text(format!("Memory: {}", info.unit_ids.join(", ")))
                .font(k.ty.small)
                .color(k.c.text_faint)
                .pl(space::GUTTER + space::GUTTER),
        );
    }
    card
}

/// One guard verdict: what the gate stopped, and why.
fn guard_row(info: &crate::model::GuardInfo, item: &crate::model::TimelineItem, k: &Kit) -> El {
    let blocked = info.outcome == "block";
    let ink = if blocked {
        k.c.danger.fg
    } else {
        k.c.warning.fg
    };
    let label = if blocked {
        "guard · 停止"
    } else {
        "guard · 警告"
    };
    col()
        .key(item.id.clone())
        .w_full()
        .pb(space::SM)
        .pl(space::GUTTER)
        .gap(space::XS)
        .child(
            row()
                .w_full()
                .gap(space::SM)
                .center_y()
                .child(text(label).font(k.ty.small_medium).color(ink))
                .child(
                    text(if info.command.as_deref().is_none_or(str::is_empty) {
                        info.tool_name.clone()
                    } else {
                        truncate(info.command.as_deref().unwrap_or_default(), 96)
                    })
                    .font(k.ty.mono)
                    .color(k.c.text_muted)
                    .grow(1.0)
                    .truncate(),
                )
                .child(
                    text(info.mode.clone())
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                ),
        )
        .child(
            text(&info.detail)
                .font(k.ty.small)
                .color(if blocked {
                    k.c.danger.fg
                } else {
                    k.c.text_muted
                })
                .w_full()
                .wrap_anywhere(),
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
        .padding(space::MD)
        .gap(space::SM)
        .radius(k.radius.md)
        .fill(k.c.warning.bg)
        .border(1.0, k.c.warning.border)
        .child(
            row()
                .w_full()
                .gap(space::SM)
                .center_y()
                .child(
                    text("needs_human")
                        .font(k.ty.small_medium)
                        .color(k.c.warning.fg),
                )
                .child(
                    text(format!("mode {}", info.mode))
                        .font(k.ty.small)
                        .color(k.c.warning.fg),
                )
                .child(
                    text(truncate(&info.summary, 90))
                        .font(k.ty.small)
                        .color(k.c.warning.fg)
                        .grow(1.0)
                        .truncate(),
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
        let mut options = row().w_full().gap(space::XS).flex_wrap();
        for (index, option) in info.options.iter().enumerate() {
            let option = option.clone();
            options = options.child(
                Button::new(truncate(option.as_str(), 56))
                    .variant(ButtonVariant::Outline)
                    .on_press(move |s: &mut AppState| s.insert_composer_text(&option))
                    .build(k)
                    .key(format!("{}:option:{index}", item.id)),
            );
        }
        card = card.child(options);
    }
    if !info.evidence.is_empty() {
        card = card.child(evidence_chips(&info.evidence, k, &item.id));
    }
    card
}

fn system_row(kind: &str, body: &str, item: &crate::model::TimelineItem, k: &Kit) -> El {
    if kind == "compaction" || kind == "branch_summary" {
        return row()
            .key(item.id.clone())
            .w_full()
            .py(space::MD)
            .gap(space::SM)
            .center_y()
            .child(el().grow(1.0).h(size::HAIRLINE).fill(k.c.border_base))
            .child(
                text(if kind == "compaction" {
                    "compaction"
                } else {
                    "branch summary"
                })
                .font(k.ty.small)
                .color(k.c.text_faint),
            )
            .child(el().grow(1.0).h(size::HAIRLINE).fill(k.c.border_base));
    }
    row()
        .key(item.id.clone())
        .w_full()
        .py(space::MD)
        .justify_center()
        .child(text(body).font(k.ty.small).color(k.c.text_faint).w_full())
}

fn composer(state: &AppState, k: &Kit) -> El {
    let Some(data) = state.selected_data() else {
        return el().h(0.0);
    };
    let running = data.running || data.summary.status == "active";
    let closed = data.closed;
    let can_send = !closed && state.ws_ready();
    let button = if running {
        Button::new("停止")
            .variant(ButtonVariant::Danger)
            .on_press(|s: &mut AppState| s.cancel_turn())
            .build(k)
    } else {
        Button::new("送信")
            .variant(ButtonVariant::Submit)
            .disabled(!can_send || state.draft.text.trim().is_empty())
            .on_press_tx(|s: &mut AppState, tx| s.send_current(tx))
            .build(k)
    };
    let placeholder = if closed {
        "このセッションは終了済みです"
    } else if running {
        "実行中です。追加の指示は介入として送られます"
    } else {
        "指示を入力…"
    };

    let mut box_ = col()
        .key("composer")
        .w_full()
        .px(space::LG)
        .pb(space::SM)
        .pt(space::SM)
        .gap(space::XS)
        .child(
            row().w_full().justify_center().child(
                col()
                    .w(state.chat_width.min(measure::CHAT_MAX))
                    .padding(space::MD)
                    .gap(space::SM)
                    .radius(k.radius.xl)
                    .fill(k.c.layer_01)
                    .border(1.0, k.c.border_base)
                    .child(
                        TextArea::new(&state.draft)
                            .plain()
                            .auto_grow(1, 8)
                            .width(None)
                            .label("Message")
                            .placeholder(placeholder)
                            .on_edit(|s: &mut AppState| &mut s.draft)
                            .read_only(closed)
                            .on_submit(|s: &mut AppState, tx| s.send_current(tx))
                            .trailing(button)
                            .build(k)
                            .key("composer-input"),
                    )
                    .child(model_line(state, data, running, closed, k)),
            ),
        )
        .child(status_line(state, data, k));
    if let Some(error) = &state.composer_error {
        box_ = box_.child(
            row()
                .w_full()
                .justify_center()
                .child(text(error).font(k.ty.small).color(k.c.danger.fg)),
        );
    }
    box_
}

/// The model row under the input: what will answer, and what the last turn cost.
fn model_line(
    state: &AppState,
    data: &crate::model::SessionData,
    running: bool,
    closed: bool,
    k: &Kit,
) -> El {
    let model = data
        .model
        .clone()
        .unwrap_or_else(|| "既定のモデル".to_owned());
    row()
        .w_full()
        .gap(space::SM)
        .center_y()
        .child(
            text(format!("+ {model}"))
                .font(k.ty.small)
                .color(k.c.text_faint),
        )
        .child(spacer())
        .child(
            text(if closed {
                "読み取り専用"
            } else if running {
                "介入できる"
            } else {
                "入力待ち"
            })
            .font(k.ty.small)
            .color(if running {
                k.c.text_accent
            } else {
                k.c.text_faint
            }),
        )
        .key(format!(
            "model-line-{}",
            state.selected.as_deref().unwrap_or("none")
        ))
}

/// One line of numbers under the input. Everything here is read from the
/// recorded events, so it agrees with what the trajectory and ops show.
fn status_line(state: &AppState, data: &crate::model::SessionData, k: &Kit) -> El {
    let stats = data.stats();
    let mut parts: Vec<String> = Vec::new();
    parts.push(format!(
        "{} ターン",
        stats.usage.turns.max(data.turn as u64)
    ));
    parts.push(format!("{} ステップ", stats.steps));
    if stats.usage.total_tokens > 0 {
        parts.push(format!("{} tok", stats.usage.short_tokens()));
    }
    if stats.usage.total_tokens > 0 {
        parts.push(format!("キャッシュ {}%", stats.usage.cache_share()));
        parts.push(stats.usage.cost());
    }
    if stats.observer_failures > 0 {
        parts.push(format!("observer 失敗 {}", stats.observer_failures));
    }
    if stats.guard_blocks > 0 {
        parts.push(format!("guard 停止 {}", stats.guard_blocks));
    }
    let last = data
        .last_event_id
        .as_deref()
        .map(event_label)
        .unwrap_or_else(|| "—".to_owned());
    row()
        .key("chat-status-line")
        .w_full()
        .h(size::STATUS_LINE)
        .justify_center()
        .gap(space::SM)
        .child(
            text(parts.join(" · "))
                .font(k.ty.small)
                .color(k.c.text_faint),
        )
        .child(
            text(format!(
                "{last} · {}",
                relative_time(&data.summary.updated_at, state.now)
            ))
            .font(k.ty.small)
            .color(k.c.text_faint),
        )
}
