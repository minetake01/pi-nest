//! The sidebar, as the design draws it: brand, search, 運用, node filters, then
//! the inbox — 要対応, 実行中, 最近 by project.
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
use crate::view::widgets::{Tone, badge_small, chip, dot, relative_time, section, spinner};

pub fn sidebar(state: &AppState, k: &Kit) -> El {
    let header = col()
        .key("sidebar-header")
        .w_full()
        .gap(0.0)
        .child(brand(state, k))
        .child(search(state, k))
        .child(nav_ops(state, k))
        .child(filters(state, k));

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
                .on_press(|s: &mut AppState| s.open_new_session())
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
                        .on_submit(|s: &mut AppState, tx| s.set_inbox_query(tx))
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

fn filters(state: &AppState, k: &Kit) -> El {
    let mut chips = row()
        .w_full()
        .gap(space::S2)
        .px(space::S4)
        .pb(space::S3)
        .flex_wrap();
    let total = state.node_session_count(None);
    let all_selected = state.node_filter.is_none();
    let all = chip(
        format!("すべて {total}"),
        all_selected,
        false,
        k,
        "filter-all",
    )
    .on_press_tx(|s: &mut AppState, tx| {
        s.set_node_filter(None, tx);
        s.select_first_visible(tx);
    });
    chips = chips.child(all);
    let mut node_ids: Vec<String> = state
        .nodes
        .iter()
        .map(|node| node.node_id.clone())
        .collect();
    for session in &state.sessions {
        if !session.node_id.is_empty() && !node_ids.contains(&session.node_id) {
            node_ids.push(session.node_id.clone());
        }
    }
    node_ids.sort();
    for node_id in node_ids {
        let selected = state.node_filter.as_deref() == Some(node_id.as_str());
        let id = node_id.clone();
        let label = truncate(&node_id, 14);
        chips = chips.child(
            chip(label, selected, false, k, &format!("filter-{node_id}")).on_press_tx(
                move |s: &mut AppState, tx| {
                    let next = if s.node_filter.as_deref() == Some(id.as_str()) {
                        None
                    } else {
                        Some(id.clone())
                    };
                    s.set_node_filter(next, tx);
                    s.select_first_visible(tx);
                },
            ),
        );
    }
    chips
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
            count,
            collapsed,
        } => {
            let name_owned = name.clone();
            let mut line = row()
                .key(format!("proj:{name}"))
                .w_full()
                .h(size::FOLD)
                .px(space::S4)
                .gap(space::S2)
                .center_y()
                .hover_fill(k.c.hover)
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
    let time = relative_time(&session.updated_at, state.now);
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
    // The nodes give way before the gear: they truncate, it stays at the edge.
    let mut nodes = row()
        .gap(space::S3)
        .center_y()
        .grow(1.0)
        .shrink()
        .min_w(0.0)
        .clip_rounded(0.0);
    for node in state.nodes.iter().take(2) {
        nodes = nodes
            .child(dot(if online(&node.node_id) {
                k.c.success.fg
            } else {
                k.c.text_faint
            }))
            .child(
                text(node.node_id.clone())
                    .font(k.ty.small)
                    .color(k.c.text_muted),
            );
    }
    line = line.child(nodes);
    line.child(
        row()
            .key("settings")
            .role("button")
            .label("設定")
            .w(14.0)
            .h(14.0)
            .center()
            .hit()
            .on_press(|s: &mut AppState| s.open_settings())
            .child(rune::icon(&icons::GEAR, 12.0).color(k.c.text_muted)),
    )
}
