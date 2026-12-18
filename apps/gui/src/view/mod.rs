//! The window: one sidebar, three screens.
//!
//! The sidebar is the inbox and stays put; the main pane is either the session
//! (with its チャット and 軌跡 tabs) or the ops screen, which is a place of its
//! own because what it shows — nodes, Memory Runner runs, Memory — is not scoped to the
//! session in front of you.

pub mod chat;
mod composer;
mod dialogs;
mod icons;
mod inbox;
mod ops;
pub mod trajectory;
mod widgets;

use rune::{Cursor, Cx, El, Phase, col, el, row, text};
use rune_kit::{Button, ButtonVariant, Kit};

use crate::app::{AppState, Connection, SessionTab};
use crate::model::{NeedsHumanInfo, short_id, truncate};
use crate::tokens::{measure, size, space};

use widgets::{banner_row, evidence_chips, status_chip};

/// The theme kit, wearing the design's palette.
///
/// The drawings and the window carry the same tokens: #141414 page, #1b1b1b and
/// #232323 layers, #2c2c2c rules, #e6e6e6 / #a3a3a3 / #6f6f6f ink, #4c8dff
/// accent, #e5a03a warning, #e5534b error, #4fbf6a ok, #222a38 selection. The
/// theme's near-misses read as a different design under a pixel comparison.
pub fn kit() -> Kit {
    let mut built = rune_theme_opencode::kit(true).clone();
    let hex = |value: &str| rune::color::hex(value).expect("design colour");
    // The drawings set 11pt text with no letter spacing; the kit's 0.05 makes
    // every label a few points wider than the column the drawing gives it.
    built.ty.small.tracking = 0.0;
    built.ty.small_medium.tracking = 0.0;
    let p = &mut built.c;
    p.page = hex("#141414");
    p.bg_base = hex("#141414");
    p.bg_deep = hex("#101010");
    p.layer_01 = hex("#1b1b1b");
    p.layer_02 = hex("#1b1b1b");
    p.layer_03 = hex("#232323");
    p.layer_04 = hex("#2a2a2a");
    p.surface_base = hex("#1b1b1b");
    p.border_base = hex("#2c2c2c");
    p.border_muted = hex("#262626");
    p.border_strong = hex("#3a3a3a");
    p.border_focus = hex("#4c8dff");
    p.text_base = hex("#e6e6e6");
    p.text_muted = hex("#a3a3a3");
    p.text_faint = hex("#6f6f6f");
    p.text_accent = hex("#4c8dff");
    p.text_contrast = hex("#ffffff");
    p.icon_base = hex("#e6e6e6");
    p.icon_muted = hex("#a3a3a3");
    p.icon_faint = hex("#6f6f6f");
    p.icon_weaker = hex("#6f6f6f");
    p.hover = hex("#232323");
    p.pressed = hex("#222a38");
    p.bg_accent = hex("#4c8dff");
    p.success = rune_kit::StateColors {
        bg: hex("#183222"),
        fg: hex("#4fbf6a"),
        border: hex("#2b6b3f"),
        icon: hex("#4fbf6a"),
    };
    p.warning = rune_kit::StateColors {
        bg: hex("#211c12"),
        fg: hex("#e5a03a"),
        border: hex("#4d3a17"),
        icon: hex("#e5a03a"),
    };
    p.danger = rune_kit::StateColors {
        bg: hex("#211616"),
        fg: hex("#e5534b"),
        border: hex("#5a2622"),
        icon: hex("#e5534b"),
    };
    built
}

pub fn view(state: &AppState, cx: &mut Cx<AppState>) -> El {
    // Whatever can be pressed shows the hand, as a link on a page does.
    cx.press_cursor(Cursor::Pointer);
    let kit = kit();
    let k = &kit;
    let mut layer: Vec<El> = Vec::new();
    // The headers are the title bar: their right end makes room for the
    // window's caption buttons.
    let caption = cx.chrome_insets().trailing;
    let body = shell(state, caption, k, &mut layer);
    if state.show_settings {
        dialogs::settings(state, k, &mut layer);
    }
    rune_kit::root(body, layer)
}

fn shell(state: &AppState, caption: f32, k: &Kit, layer: &mut Vec<El>) -> El {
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
            .child(ops::body(state, caption, k))
    } else if state.screen == crate::app::Screen::Composer {
        col()
            .key("composer-pane")
            .w_full()
            .h_full()
            .min_h(0.0)
            .fill(k.c.page)
            .child(connection_banner(state, k))
            .child(last_error_banner(state, k))
            .child(composer::body(state, caption, k, layer))
    } else {
        col()
            .key("main-pane")
            .w_full()
            .h_full()
            .min_h(0.0)
            .fill(k.c.page)
            .child(main_header(state, caption, k, layer))
            .child(if state.selected_data().is_some() {
                tab_strip(state, k)
            } else {
                rune::el().h(0.0)
            })
            .child(connection_banner(state, k))
            .child(session_banner(state, k))
            .child(last_error_banner(state, k))
            .child(match state.session_tab {
                SessionTab::Chat => chat::body(state, k, layer),
                SessionTab::Trajectory => trajectory::body(state, k),
            })
    };

    // The drawing is two columns and nothing above them: the sidebar, its 1pt
    // rule, and the main pane, from the window's top edge down. The rule is
    // also the sidebar's grip.
    // `.side` is 272 wide with its 1pt rule inside, so the rule is the
    // sidebar's own right border and the main pane starts at 272.
    row()
        .key("shell")
        .w_full()
        .h_full()
        .fill(k.c.page)
        .child(
            inbox::sidebar(state, k)
                .border_sides([0.0, size::HAIRLINE, 0.0, 0.0], k.c.border_base)
                .child(sidebar_grip()),
        )
        .child(main.grow(1.0).min_w(0.0))
}

/// A 6pt hit area over the sidebar's right rule: dragging it sets the width,
/// a double press restores the drawing's 272.
fn sidebar_grip() -> El {
    el().key("sidebar-grip")
        .role("separator")
        .label("サイドバーの幅")
        .pin(None, Some(0.0), Some(-(measure::GRIP / 2.0)), Some(0.0))
        .w(measure::GRIP)
        .child(
            el().w_full()
                .h_full()
                .hit()
                .cursor(Cursor::ResizeEw)
                .on_drag(|s: &mut AppState, drag, _tx| match drag.phase {
                    Phase::Down => s.begin_sidebar_resize(),
                    Phase::Move => {
                        let base = s.sidebar_drag_base();
                        s.set_sidebar_width(base + drag.dx);
                    }
                    Phase::Up => {}
                })
                .on_double_press(|s: &mut AppState| s.reset_sidebar_width()),
        )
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

/// The most of a header's "project · node" it shows, in characters.
const SUBTITLE_CHARS: usize = 40;

fn main_header(state: &AppState, caption: f32, k: &Kit, layer: &mut Vec<El>) -> El {
    let data = state.selected_data();
    let summary = state.selected_summary();
    // The same name the sidebar row shows, so the two never disagree.
    let title = summary
        .map(|summary| state.session_title(summary))
        .or_else(|| data.map(|data| data.display_title()))
        .unwrap_or_else(|| "セッションを選択".to_owned());
    let mut subtitle = String::new();
    if let Some(summary) = summary {
        let project = state
            .project_name(summary.project_id.as_deref())
            .unwrap_or_else(|| "global".to_owned());
        // Online is the default and goes unsaid; only its absence is news.
        let node = match state.node(&summary.node_id) {
            Some(node) if node.online => short_id(&node.node_id),
            Some(node) => format!("{} · オフライン", short_id(&node.node_id)),
            None => format!("{} · 不明なノード", short_id(&summary.node_id)),
        };
        subtitle = format!("{project} · {node}");
    }

    // What a session needs while it is read is nothing: resuming happens on
    // send, and the rarer acts (closing it, copying its id) wait behind ⋯.
    // A new session starts from the sidebar's ＋ 新規 alone.
    let status_source = data.map(|data| &data.summary).or(summary);
    let actions = data.map(|data| session_menu(state, data, k, layer));

    // The design's title bar is one line: the title, the state badge, which
    // project and node it belongs to, then the actions at the far right.
    let mut describe = Vec::new();
    if let Some(summary) = status_source {
        describe.push(status_chip(&summary.status, summary.awaiting_approval(), k));
        if !summary.harness.is_empty() {
            describe.push(widgets::badge(&summary.harness, widgets::Tone::Plain, k));
        }
    }
    if !subtitle.is_empty() {
        // Where the session runs is read whole: it keeps its width and the
        // title gives way instead. Its words are capped, so a very long
        // project or node name cannot take the line from the title.
        describe.push(
            text(truncate(&subtitle, SUBTITLE_CHARS))
                .font(k.ty.small)
                .color(k.c.text_muted),
        );
    }
    widgets::title_bar(
        "main-header",
        text(title)
            .font(k.ty.ui_medium)
            .color(k.c.text_base)
            .truncate(),
        describe,
        actions,
        caption,
        k,
    )
}
/// The session's ⋯ menu: what a person does to a session rather than in it.
fn session_menu(
    state: &AppState,
    data: &crate::model::SessionData,
    k: &Kit,
    layer: &mut Vec<El>,
) -> El {
    let session_id = data.summary.session_id.clone();
    let trigger = row()
        .key("session-menu")
        .role("button")
        .label("このセッションの操作")
        .w(size::ROW)
        .h(size::ROW)
        .center()
        .radius(crate::tokens::radius::R1)
        .hover_fill(k.c.hover)
        .on_press(|s: &mut AppState| s.session_menu_open = !s.session_menu_open)
        .child(text("⋯").font(k.ty.ui).color(k.c.text_muted));
    let copy_id = session_id.clone();
    let node_id = data.summary.node_id.clone();
    let mut menu = rune_kit::Menu::new("session-actions")
        .label("このセッションの操作")
        .trigger(trigger)
        .placement(rune_kit::Placement::BottomEnd)
        .min_width(200.0)
        .open(state.session_menu_open)
        .on_close(|s: &mut AppState| s.session_menu_open = false)
        .item(
            rune_kit::MenuItem::new("セッション ID をコピー")
                .key("copy-session-id")
                .on_select_tx(move |s: &mut AppState, tx| {
                    tx.copy(copy_id.clone());
                    s.session_menu_open = false;
                }),
        )
        .item(
            rune_kit::MenuItem::new("ノードを運用で見る")
                .key("open-node")
                .on_select_tx(move |s: &mut AppState, tx| {
                    s.session_menu_open = false;
                    s.open_node_in_ops(node_id.clone(), tx);
                }),
        );
    if !data.closed {
        menu = menu.separator().item(
            rune_kit::MenuItem::new("セッションを閉じる")
                .key("close-session")
                .danger(true)
                .on_select_tx(|s: &mut AppState, tx| {
                    s.session_menu_open = false;
                    s.close_session(tx);
                }),
        );
    }
    menu.build(k, layer)
}

fn tab_strip(state: &AppState, k: &Kit) -> El {
    let selected = match state.session_tab {
        SessionTab::Chat => "chat",
        SessionTab::Trajectory => "trajectory",
    };
    widgets::tab_strip(
        "session-tabs",
        vec![
            widgets::tab(
                "チャット",
                selected == "chat",
                "tab-chat",
                |s: &mut AppState, tx| s.set_session_tab(SessionTab::Chat, tx),
                k,
            ),
            widgets::tab(
                "軌跡",
                selected == "trajectory",
                "tab-trajectory",
                |s: &mut AppState, tx| s.set_session_tab(SessionTab::Trajectory, tx),
                k,
            ),
        ],
        k,
    )
}
fn connection_banner(state: &AppState, k: &Kit) -> El {
    match &state.connection {
        Connection::Ready | Connection::Disconnected => rune::el().h(0.0),
        Connection::Connecting => banner_row(
            "Hub に再接続しています…",
            k.c.warning.fg,
            k.c.warning.bg,
            None,
            k,
        ),
        Connection::Initializing => banner_row(
            "Hub と Pi を初期化しています…",
            k.c.warning.fg,
            k.c.warning.bg,
            None,
            k,
        ),
        Connection::Error(error) => banner_row(
            &format!("接続エラー: {error}"),
            k.c.danger.fg,
            k.c.danger.bg,
            None,
            k,
        ),
    }
}

fn session_banner(state: &AppState, k: &Kit) -> El {
    let Some(data) = state.selected_data() else {
        return rune::el().h(0.0);
    };
    if let Some(perm) = data.pending_permissions.first() {
        return permission_banner(perm, k);
    }
    if let Some(info) = &data.banner {
        return needs_human_banner(info, k);
    }
    if data.closed {
        return banner_row(
            "このセッションは終了済みです（読み取り専用）。",
            k.c.text_muted,
            k.c.layer_02,
            None,
            k,
        );
    }
    if let Some(error) = &data.error {
        return banner_row(
            error,
            k.c.danger.fg,
            k.c.danger.bg,
            Some(
                Button::new("再読込")
                    .variant(ButtonVariant::Outline)
                    .on_press_tx(|s: &mut AppState, tx| s.retry_selected(tx))
                    .build(k),
            ),
            k,
        )
        .key("session-error");
    }
    rune::el().h(0.0)
}

fn last_error_banner(state: &AppState, k: &Kit) -> El {
    let Some(error) = &state.last_error else {
        return rune::el().h(0.0);
    };
    banner_row(
        &truncate(error, 180),
        k.c.danger.fg,
        k.c.danger.bg,
        Some(
            Button::new("閉じる")
                .variant(ButtonVariant::Ghost)
                .on_press(|s: &mut AppState| s.clear_last_error())
                .build(k),
        ),
        k,
    )
    .key("last-error")
}

fn permission_banner(perm: &crate::model::PendingPermission, k: &Kit) -> El {
    let mut actions = row().gap(space::S2).center_y();
    let options: Vec<(String, String)> = if perm.options.is_empty() {
        vec![
            ("allow_once".to_owned(), "1回許可".to_owned()),
            ("reject_once".to_owned(), "拒否".to_owned()),
        ]
    } else {
        perm.options
            .iter()
            .map(|o| (o.kind.clone(), truncate(&o.name, 16)))
            .collect()
    };
    for (decision, label) in options {
        let session_id = perm.session_id.clone();
        let request_id = perm.request_id.clone();
        let variant = if decision.starts_with("allow") {
            ButtonVariant::Contrast
        } else {
            ButtonVariant::Outline
        };
        actions = actions.child(
            Button::new(label)
                .variant(variant)
                .on_press(move |s: &mut AppState| {
                    s.respond_permission(session_id.clone(), request_id.clone(), decision.clone())
                })
                .build(k),
        );
    }
    let detail = perm
        .command
        .as_deref()
        .or(perm.description.as_deref())
        .unwrap_or(&perm.title);
    row()
        .key(format!("permission-banner:{}", perm.request_id))
        .w_full()
        .px(space::S4)
        .py(space::S2)
        .gap(space::S3)
        .center_y()
        .fill(k.c.warning.bg)
        .border(1.0, k.c.warning.border)
        .child(widgets::badge("承認待ち", widgets::Tone::Warn, k))
        .child(
            col()
                .grow(1.0)
                .min_w(0.0)
                .gap(2.0)
                .child(
                    text(format!(
                        "{} · {}",
                        perm.tool_name,
                        truncate(&perm.title, 80)
                    ))
                    .font(k.ty.small_medium)
                    .color(k.c.warning.fg)
                    .truncate(),
                )
                .child(
                    text(truncate(detail, 140))
                        .font(k.ty.mono)
                        .color(k.c.text_base)
                        .truncate(),
                ),
        )
        .child(actions)
}

fn needs_human_banner(info: &NeedsHumanInfo, k: &Kit) -> El {
    let mut body = col()
        .w_full()
        .px(space::S5)
        .py(space::S4)
        .gap(space::S2)
        .fill(k.c.warning.bg)
        // A strip under the tab strip's hairline: only its lower edge is new.
        .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k.c.warning.border)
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
                .w_full()
                .wrap_anywhere(),
        );
    if !info.options.is_empty() {
        body = body.child(crate::view::widgets::option_buttons(
            &info.options,
            "needs-option",
            56,
            space::S3,
            k,
        ));
    }
    if !info.evidence.is_empty() {
        body = body.child(evidence_chips(&info.evidence, k, "banner"));
    }
    body
}
