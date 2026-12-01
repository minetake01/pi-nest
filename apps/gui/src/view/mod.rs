//! The window: one sidebar, three screens.
//!
//! The sidebar is the inbox and stays put; the main pane is either the session
//! (with its チャット and 軌跡 tabs) or the ops screen, which is a place of its
//! own because what it shows — nodes, meta runs, Memory — is not scoped to the
//! session in front of you.

pub mod chat;
mod composer;
mod dialogs;
mod icons;
mod inbox;
mod ops;
pub mod trajectory;
mod widgets;

use rune::{Cursor, Cx, El, Phase, col, el, row, spacer, text};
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
                SessionTab::Chat => chat::body(state, k),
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
    let mut actions = row().gap(space::S4).center_y();
    let status_source = data.map(|data| &data.summary).or(summary);
    // A new session starts from the sidebar's ＋ 新規 alone.
    if let Some(data) = data {
        actions = actions.child(session_menu(state, data, k, layer));
    }

    // The design's title bar is one line: the title, the state badge, which
    // project and node it belongs to, then the actions at the far right.
    row()
        .key("main-header")
        // With no title bar above, the header is where the window is held.
        .window_drag()
        .w_full()
        .h(size::HEAD)
        .pl(space::S5)
        .pr(space::S5 + caption)
        .gap(space::S3)
        .center_y()
        .fill(k.c.bg_base)
        .child(
            text(title)
                .font(k.ty.ui_medium)
                .color(k.c.text_base)
                .shrink()
                .truncate(),
        )
        .child(match status_source {
            Some(summary) => status_chip(&summary.status, summary.needs_human, k),
            None => rune::el().w(0.0).h(0.0),
        })
        .child(
            text(subtitle)
                .font(k.ty.small)
                .color(k.c.text_muted)
                .shrink()
                .truncate(),
        )
        .child(spacer())
        .child(actions)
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
    row()
        .key("session-tabs")
        .w_full()
        .h(size::TABS)
        .px(space::S5)
        .gap(space::S5)
        .fill(k.c.bg_base)
        .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k.c.border_base)
        .child(widgets::tab(
            "チャット",
            selected == "chat",
            "tab-chat",
            |s: &mut AppState, tx| s.set_session_tab(SessionTab::Chat, tx),
            k,
        ))
        .child(widgets::tab(
            "軌跡",
            selected == "trajectory",
            "tab-trajectory",
            |s: &mut AppState, tx| s.set_session_tab(SessionTab::Trajectory, tx),
            k,
        ))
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
                    .help(option.clone())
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
