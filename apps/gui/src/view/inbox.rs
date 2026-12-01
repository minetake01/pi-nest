//! The sidebar, as the design draws it: brand, search, 運用, then the inbox —
//! 要対応, 実行中, 最近 by project.
//!
//! Rows are 28 points and every one is a single line, which is what lets an
//! 820-point window hold about twenty-five sessions. The list is virtualised,
//! so a thousand sessions cost the same as thirty. A project in 最近 folds shut
//! and then shows how many sessions it hides.

use rune::{El, col, row, text};
use rune_kit::{Button, ButtonVariant, Kit, Sidebar, TextInput};

use crate::app::{AppState, InboxRow, OpsTab, Screen};
use crate::model::truncate;
use crate::tokens::{radius, size, space};
use crate::view::icons;
use crate::view::widgets::{Tone, badge_small, dot, relative_time, section, spinner};

const GEAR: f32 = 12.0;
const GEAR_HIT: f32 = 24.0;

pub fn sidebar(state: &AppState, k: &Kit) -> El {
    let header = col()
        .key("sidebar-header")
        .w_full()
        .gap(0.0)
        .child(brand(state, k))
        .child(search(state, k))
        .child(nav_ops(state, k));

    // The design draws the sidebar edge-to-edge: the rows carry their own 12pt
    // padding, so the list adds none.
    let sidebar = Sidebar::new()
        .row_height(size::ROW)
        .inset(0.0)
        .header_padding(0.0, 0.0)
        .header_gap(0.0)
        .row_gap(0.0)
        .header(header);

    // The footer sits on the sidebar's bottom edge, as the drawing's `.sfoot`;
    // the kit's footer slot pads it, so it is attached here instead.
    let list = sidebar
        .virtual_rows(
            state.inbox.len(),
            |s: &AppState, index| match s.inbox.get(index) {
                Some(InboxRow::Section { title, .. }) => format!("sec:{title}").into(),
                Some(InboxRow::Project { name, .. }) => format!("proj:{name}").into(),
                Some(InboxRow::Session { index: session, .. }) => s
                    .sessions
                    .get(*session)
                    .map(|session| format!("s:{}", session.session_id))
                    .unwrap_or_else(|| format!("s:missing:{index}"))
                    .into(),
                None => format!("row:{index}").into(),
            },
            |s: &AppState, index| build_row(s, index),
        )
        .build(k)
        .grow(1.0)
        .min_h(0.0);
    col()
        .key("sidebar-pane")
        .w(state.sidebar_width)
        .h_full()
        .min_h(0.0)
        .fill(k.c.bg_deep)
        .child(list)
        .child(footer(state, k))
}

fn brand(_state: &AppState, k: &Kit) -> El {
    row()
        .key("sidebar-brand")
        .window_drag()
        .w_full()
        .h(size::BRAND)
        .px(space::S4)
        .center_y()
        .child(
            text("PiNest")
                .font(k.ty.ui_medium)
                .color(k.c.text_base)
                .grow(1.0),
        )
        .child(
            Button::new("＋ 新規")
                .variant(ButtonVariant::Neutral)
                .on_press(|s: &mut AppState| s.open_new_session(None))
                .build(k)
                .key("new-session"),
        )
}

fn search(state: &AppState, k: &Kit) -> El {
    row()
        .key("sidebar-search")
        .w_full()
        .px(space::S4)
        .pb(space::S3)
        .child(
            // The design's field: one border, the lens inside it, then the
            // placeholder. Rune's plain field gives the field without a border.
            row()
                .w_full()
                .h(26.0)
                .px(space::S3)
                .gap(space::S2)
                .center_y()
                .radius(radius::R1)
                .border(size::HAIRLINE, k.c.border_base)
                .child(rune::icon(&icons::SEARCH, 12.0).color(k.c.text_faint))
                .child(
                    TextInput::new(&state.inbox_query)
                        .plain()
                        .placeholder("セッションを検索")
                        .on_edit(|s: &mut AppState| &mut s.inbox_query)
                        .on_change(|s: &mut AppState, _tx| s.query_changed())
                        .build(k)
                        .key("inbox-search")
                        .grow(1.0),
                ),
        )
}

/// 運用 is a place, not a tab: nodes, meta runs and Memory belong to the Hub,
/// not to the session in front of you.
fn nav_ops(state: &AppState, k: &Kit) -> El {
    let selected = state.screen == Screen::Ops;
    let waiting = state.needs_human_count();
    let mut line = row()
        .key("inbox-ops")
        .w_full()
        .h(size::ROW)
        .mb(space::S2)
        .px(space::S4)
        .gap(space::S3)
        .center_y()
        .radius(radius::R1)
        .hover_fill(k.c.hover)
        .on_press_tx(|s: &mut AppState, tx| s.open_ops(OpsTab::Overview, tx))
        .child(
            row()
                .w(14.0)
                .center()
                .child(rune::icon(&icons::PANEL, 13.0).color(k.c.text_faint)),
        )
        .child(
            text("運用")
                .font(k.ty.ui)
                .color(if selected {
                    k.c.text_base
                } else {
                    k.c.text_muted
                })
                .grow(1.0),
        );
    if waiting > 0 {
        line = line.child(badge_small(&waiting.to_string(), Tone::Warn, k));
    }
    // Only the selection is painted; every other row shows the sidebar.
    if selected {
        line.fill(k.c.pressed)
    } else {
        line
    }
}

fn build_row(state: &AppState, index: usize) -> El {
    let k = crate::view::kit();
    let k = &k;
    let Some(entry) = state.inbox.get(index) else {
        return el_h(0.0);
    };
    match entry {
        InboxRow::Section { title, count } => {
            let tone = if *title == "要対応" {
                Some(k.c.warning.fg)
            } else {
                None
            };
            section(title, *count, tone, k).key(format!("sec:{title}"))
        }
        InboxRow::Project {
            name,
            project_id,
            count,
            collapsed,
        } => {
            let name_owned = name.clone();
            // The row's `+` opens the composer with this project preselected;
            // it appears only while the pointer is on the row.
            let plus = project_id.clone().map(|project_id| {
                row()
                    .key(format!("proj-add:{name}"))
                    .role("button")
                    .label(format!("{name} の新規セッション"))
                    .w(20.0)
                    .h(20.0)
                    .center()
                    .radius(radius::R1)
                    .hover_fill(k.c.layer_04)
                    .on_press(move |s: &mut AppState| s.open_new_session(Some(project_id.clone())))
                    .child(rune::icon(&icons::PLUS, 12.0).color(k.c.text_muted))
                    // A member of the row's hover group: visible only while the
                    // pointer is on the row itself.
                    .group_opacity(0.0, 1.0)
            });
            let mut line = row()
                .key(format!("proj:{name}"))
                .w_full()
                .h(size::FOLD)
                .px(space::S4)
                .gap(space::S2)
                .center_y()
                .hover_fill(k.c.hover)
                .hover_group()
                .on_press_tx(move |s: &mut AppState, tx| s.toggle_project(name_owned.clone(), tx))
                .child(
                    rune::icon(
                        if *collapsed {
                            &icons::TRIANGLE_RIGHT
                        } else {
                            &icons::TRIANGLE_DOWN
                        },
                        10.0,
                    )
                    .color(k.c.text_faint),
                )
                .child(
                    text(truncate(name, 24))
                        .font(k.ty.small)
                        .color(k.c.text_faint)
                        .grow(1.0)
                        .truncate(),
                );
            if let Some(plus) = plus {
                line = line.child(plus);
            }
            if *collapsed {
                line = line.child(
                    text(count.to_string())
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                );
            }
            line
        }
        InboxRow::Session { index, sub } => {
            let Some(session) = state.sessions.get(*index) else {
                return el_h(0.0);
            };
            session_row(state, session, *sub)
        }
    }
}

fn el_h(height: f32) -> El {
    rune::el().h(height)
}

fn session_row(state: &AppState, session: &crate::model::SessionSummary, sub: bool) -> El {
    let k = crate::view::kit();
    let k = &k;
    let selected = state.screen == Screen::Session
        && state.selected.as_deref() == Some(session.session_id.as_str());
    let (status, needs_human, running) = state
        .data
        .get(&session.session_id)
        .map(|data| {
            (
                data.summary.status.clone(),
                data.summary.needs_human,
                data.running || data.summary.status == "active",
            )
        })
        .unwrap_or_else(|| {
            (
                session.status.clone(),
                session.needs_human,
                session.status == "active",
            )
        });

    // The mark says what the row is: waiting or running. An idle row has no
    // slot at all, so its title starts where the drawing's `.row.sub .t` does.
    let mark = if needs_human || status == "needs_human" {
        Some(dot(k.c.warning.fg))
    } else if running {
        Some(spinner(k))
    } else {
        None
    };
    let title = state.session_title(session);
    let session_id = session.session_id.clone();
    let time = relative_time(&session.updated_at, state.wall_now());
    let mut line = row()
        .key(format!("s:{}", session.session_id))
        .role("row")
        .label(title.clone())
        .description(format!(
            "{}, {time}",
            if sub { "project" } else { "session" }
        ))
        .w_full()
        .h(size::ROW)
        .pl(if sub { size::SUB_INDENT } else { space::S4 })
        .pr(space::S4)
        .gap(space::S3)
        .center_y()
        .hover_fill(k.c.hover)
        .on_press_tx(move |s: &mut AppState, tx| s.select_session(session_id.clone(), tx));
    if selected {
        line = line.fill(k.c.pressed);
    }
    if let Some(mark) = mark {
        line = line.child(row().w(14.0).center().child(mark));
    }
    line.child(
        text(truncate(&title, 44))
            .font(k.ty.ui)
            .color(k.c.text_base)
            .grow(1.0)
            .truncate(),
    )
    .child(text(time).font(k.ty.small).color(k.c.text_faint))
}

fn footer(state: &AppState, k: &Kit) -> El {
    let online = |node_id: &str| state.node(node_id).map(|node| node.online).unwrap_or(false);
    let mut line = row()
        .key("sidebar-footer")
        .w_full()
        .h(size::FOOT)
        .px(space::S4)
        .gap(space::S3)
        .center_y()
        .border_sides([size::HAIRLINE, 0.0, 0.0, 0.0], k.c.border_base)
        .child(dot(if state.ws_ready() {
            k.c.success.fg
        } else {
            k.c.warning.fg
        }))
        .child(
            text(crate::view::connection_text(state))
                .font(k.ty.small)
                .color(k.c.text_muted),
        )
        .child(text("·").font(k.ty.small).color(k.c.text_faint));
    // The nodes give way before the gear: they truncate, it stays at the edge,
    // and the whole list is one press away on the ops screen.
    let mut nodes = row()
        .key("footer-nodes")
        .role("button")
        .label("ノードを運用で見る")
        .on_press_tx(|s: &mut AppState, tx| s.open_ops(OpsTab::Nodes, tx))
        .gap(space::S3)
        .center_y()
        .grow(1.0)
        .shrink()
        .min_w(0.0)
        .clip_rounded(0.0);
    // One line that ends in an ellipsis: the nodes that can run a session by
    // name, the rest as a count.
    let up: Vec<&str> = state
        .nodes
        .iter()
        .filter(|node| online(&node.node_id))
        .map(|node| node.node_id.as_str())
        .collect();
    let down = state.nodes.len() - up.len();
    // Short words, so a narrow sidebar cuts the tail of a list and never the
    // verdict that nothing is online.
    let summary = match (up.len(), down) {
        (0, 0) => "ノードなし".to_owned(),
        (_, 0) => up.join(", "),
        (online, down) => format!("オンライン {online}/{}", online + down),
    };
    nodes = nodes
        .child(dot(if up.is_empty() {
            k.c.text_faint
        } else {
            k.c.success.fg
        }))
        .child(
            text(summary)
                .font(k.ty.small)
                .color(k.c.text_muted)
                .shrink()
                .min_w(0.0)
                .truncate(),
        );
    line = line.child(nodes);
    // The gear is drawn 12pt but pressed as a 24pt square; the bar's right
    // padding gives back the difference so the icon stays where it was drawn.
    line.pr(space::S4 - (GEAR_HIT - GEAR) / 2.0).child(
        row()
            .key("settings")
            .role("button")
            .label("設定")
            .w(GEAR_HIT)
            .h(GEAR_HIT)
            .center()
            .radius(radius::R1)
            .hover_fill(k.c.hover)
            .hit()
            .on_press(|s: &mut AppState| s.open_settings())
            .child(rune::icon(&icons::GEAR, GEAR).color(k.c.text_muted)),
    )
}
