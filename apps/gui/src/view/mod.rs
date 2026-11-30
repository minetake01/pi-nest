//! The window: one sidebar, three screens.
//!
//! The sidebar is the inbox and stays put; the main pane is either the session
//! (with its チャット and 軌跡 tabs) or the ops screen, which is a place of its
//! own because what it shows — nodes, meta runs, Memory — is not scoped to the
//! session in front of you.

pub mod chat;
mod dialogs;
mod icons;
mod inbox;
mod ops;
pub mod trajectory;
mod widgets;

use rune::{Cx, El, col, row, spacer, text};
use rune_kit::{Button, ButtonVariant, Kit, SegmentedControl, SplitView};

use crate::app::{AppState, Connection, SessionTab};
use crate::model::{NeedsHumanInfo, short_id, truncate};
use crate::tokens::{size, space};

use widgets::{banner_row, evidence_chips, status_chip};

pub fn view(state: &AppState, _cx: &mut Cx<AppState>) -> El {
    let k = rune_theme_opencode::kit(true);
    let mut layer: Vec<El> = Vec::new();
    let body = if state.show_settings {
        dialogs::settings_view(state, k)
    } else {
        shell(state, k, &mut layer)
    };
    rune_kit::root(body, layer)
}

fn shell(state: &AppState, k: &Kit, layer: &mut Vec<El>) -> El {
    if let Some(dialog) = &state.new_session {
        dialogs::new_session(state, dialog, k, layer);
    }
    if let Some(evidence) = &state.evidence {
        dialogs::evidence(state, evidence, k, layer);
    }

    let main = if state.screen == crate::app::Screen::Ops {
        col()
            .key("ops-pane")
            .w_full()
            .h_full()
            .min_h(0.0)
            .fill(k.c.page)
            .child(connection_banner(state, k))
            .child(last_error_banner(state, k))
            .child(ops::body(state, k))
    } else {
        col()
            .key("main-pane")
            .w_full()
            .h_full()
            .min_h(0.0)
            .fill(k.c.page)
            .child(main_header(state, k))
            .child(if state.selected_data().is_some() {
                tab_strip(state, k)
            } else {
                rune::el().h(0.0)
            })
            .child(connection_banner(state, k))
            .child(session_banner(state, k))
            .child(last_error_banner(state, k))
            .child(match state.session_tab {
                SessionTab::Chat => chat::body(state, k),
                SessionTab::Trajectory => trajectory::body(state, k),
            })
    };

    SplitView::new(main)
        .sidebar(
            &state.pane,
            |s: &mut AppState| &mut s.pane,
            inbox::sidebar(state, k),
        )
        .build(k)
}

pub fn connection_text(state: &AppState) -> String {
    match &state.connection {
        Connection::Ready => "Hub 接続中".to_owned(),
        Connection::Connecting => "再接続中…".to_owned(),
        Connection::Initializing => "初期化中…".to_owned(),
        Connection::Error(error) => format!("エラー: {}", truncate(error, 32)),
        Connection::Disconnected => "オフライン".to_owned(),
    }
}

fn main_header(state: &AppState, k: &Kit) -> El {
    let data = state.selected_data();
    let summary = state.selected_summary();
    let title = data
        .map(|data| data.display_title())
        .unwrap_or_else(|| "セッションを選択".to_owned());
    let mut subtitle = String::new();
    if let Some(summary) = summary {
        let project = state
            .project_name(summary.project_id.as_deref())
            .unwrap_or_else(|| "global".to_owned());
        let node = state
            .node(&summary.node_id)
            .map(|node| {
                format!(
                    "{} · {}",
                    short_id(&node.node_id),
                    if node.online { "online" } else { "offline" }
                )
            })
            .unwrap_or_else(|| format!("{} · unknown node", short_id(&summary.node_id)));
        subtitle = format!("{project} · {node}");
    }

    let mut actions = row().gap(space::S3).center_y();
    let status_source = data.map(|data| &data.summary).or(summary);
    if let Some(summary) = status_source {
        actions = actions.child(status_chip(&summary.status, summary.needs_human, k));
    }
    if let Some(data) = data
        && !data.closed
        && data.cwd.is_some()
    {
        actions = actions.child(
            Button::new("再開先 v")
                .variant(ButtonVariant::Outline)
                .disabled(data.running || data.summary.status == "active")
                .on_press_tx(|s: &mut AppState, tx| s.resume_selected(tx))
                .build(k)
                .key("resume"),
        );
    }
    if data.is_some() {
        actions = actions
            .child(
                Button::new("閉じる")
                    .variant(ButtonVariant::Ghost)
                    .on_press_tx(|s: &mut AppState, tx| s.close_session(tx))
                    .build(k)
                    .key("close-session"),
            )
            .child(
                rune_kit::IconButton::new(&crate::view::icons::GEAR)
                    .label("このセッションの操作")
                    .variant(rune_kit::IconButtonVariant::Ghost)
                    .on_press(|s: &mut AppState| s.open_settings())
                    .build(k)
                    .key("session-menu"),
            );
    }
    if data.is_none() {
        actions = actions.child(
            Button::new("+ 新規")
                .variant(ButtonVariant::Neutral)
                .on_press(|s: &mut AppState| s.open_new_session())
                .build(k)
                .key("new-session-empty"),
        );
    }

    col()
        .key("main-header")
        .w_full()
        .h(size::HEAD)
        .px(space::S5)
        .gap(2.0)
        .justify_center()
        .fill(k.c.bg_base)
        .border(size::HAIRLINE, k.c.border_base)
        .child(
            row()
                .w_full()
                .gap(space::S4)
                .center_y()
                .child(
                    col()
                        .grow(1.0)
                        .shrink()
                        .gap(1.0)
                        .child(
                            text(title)
                                .font(k.ty.body_medium)
                                .color(k.c.text_base)
                                .truncate(),
                        )
                        .child(text(subtitle).font(k.ty.small).color(k.c.text_faint)),
                )
                .child(actions),
        )
}

fn tab_strip(state: &AppState, k: &Kit) -> El {
    let selected = match state.session_tab {
        SessionTab::Chat => 0,
        SessionTab::Trajectory => 1,
    };
    row()
        .key("session-tabs")
        .w_full()
        .h(size::TABS)
        .px(space::S3)
        .gap(space::S3)
        .center_y()
        .fill(k.c.bg_base)
        .border(size::HAIRLINE, k.c.border_base)
        .child(
            SegmentedControl::new(&["チャット", "軌跡"], Some(selected))
                .as_tabs()
                .on_pick(|s: &mut AppState, index, tx| {
                    let tab = if index == 0 {
                        SessionTab::Chat
                    } else {
                        SessionTab::Trajectory
                    };
                    s.set_session_tab(tab, tx);
                })
                .build(k)
                .key("session-tab-strip"),
        )
        .child(spacer())
        .child(
            text(match state.selected_data() {
                Some(data) if data.stats().generation > 0 => {
                    format!("gen {}", data.stats().generation)
                }
                _ => String::new(),
            })
            .font(k.ty.small)
            .color(k.c.text_faint),
        )
}

fn connection_banner(state: &AppState, k: &Kit) -> El {
    match &state.connection {
        Connection::Ready | Connection::Disconnected => rune::el().h(0.0),
        Connection::Connecting => {
            banner_row("Hub に再接続しています…", k.c.warning.fg, k.c.warning.bg, k)
        }
        Connection::Initializing => banner_row(
            "Hub と ACP を初期化しています…",
            k.c.warning.fg,
            k.c.warning.bg,
            k,
        ),
        Connection::Error(error) => banner_row(
            &format!("接続エラー: {error}"),
            k.c.danger.fg,
            k.c.danger.bg,
            k,
        ),
    }
}

fn session_banner(state: &AppState, k: &Kit) -> El {
    let Some(data) = state.selected_data() else {
        return rune::el().h(0.0);
    };
    if let Some(info) = &data.banner {
        return needs_human_banner(info, k);
    }
    if data.closed {
        return banner_row(
            "このセッションは終了済みです（読み取り専用）。",
            k.c.text_muted,
            k.c.layer_02,
            k,
        );
    }
    if let Some(error) = &data.error {
        return row()
            .w_full()
            .min_h(32.0)
            .px(space::S5)
            .py(space::S3)
            .gap(space::S3)
            .center_y()
            .fill(k.c.danger.bg)
            .child(text(error).font(k.ty.small).color(k.c.danger.fg).w_full())
            .child(
                Button::new("再読込")
                    .variant(ButtonVariant::Outline)
                    .on_press_tx(|s: &mut AppState, tx| s.retry_selected(tx))
                    .build(k),
            );
    }
    rune::el().h(0.0)
}

fn last_error_banner(state: &AppState, k: &Kit) -> El {
    let Some(error) = &state.last_error else {
        return rune::el().h(0.0);
    };
    row()
        .key("last-error")
        .w_full()
        .min_h(30.0)
        .px(space::S5)
        .py(space::S2)
        .gap(space::S3)
        .center_y()
        .fill(k.c.danger.bg)
        .child(
            text(truncate(error, 180))
                .font(k.ty.small)
                .color(k.c.danger.fg)
                .grow(1.0),
        )
        .child(
            Button::new("閉じる")
                .variant(ButtonVariant::Ghost)
                .on_press(|s: &mut AppState| s.clear_last_error())
                .build(k),
        )
}

fn needs_human_banner(info: &NeedsHumanInfo, k: &Kit) -> El {
    let mut body = col()
        .w_full()
        .px(space::S5)
        .py(space::S4)
        .gap(space::S2)
        .fill(k.c.warning.bg)
        .border(1.0, k.c.warning.border)
        .child(
            row()
                .w_full()
                .gap(space::S3)
                .center_y()
                .child(
                    text("needs_human")
                        .font(k.ty.small_medium)
                        .color(k.c.warning.fg),
                )
                .child(
                    text("人間の判断待ち")
                        .font(k.ty.small)
                        .color(k.c.warning.fg),
                ),
        )
        .child(
            text(&info.summary)
                .font(k.ty.ui)
                .color(k.c.text_base)
                .w_full(),
        );
    if !info.options.is_empty() {
        let mut options = row().w_full().gap(space::S3).flex_wrap();
        for (index, option) in info.options.iter().enumerate() {
            let option = option.clone();
            options = options.child(
                Button::new(truncate(option.as_str(), 56))
                    .variant(ButtonVariant::Outline)
                    .on_press(move |s: &mut AppState| s.insert_composer_text(&option))
                    .build(k)
                    .key(format!("needs-option-{index}")),
            );
        }
        body = body.child(options);
    }
    if !info.evidence.is_empty() {
        body = body.child(evidence_chips(&info.evidence, k, "banner"));
    }
    body
}
