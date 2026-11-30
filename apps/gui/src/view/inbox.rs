//! The sidebar: the inbox, in the order attention moves.
//!
//! Rows are 24pt single lines so a window keeps about twenty-eight of them; the
//! list is virtualised, so a thousand sessions cost the same as thirty. The
//! sections say what kind of attention a session wants — 要対応, 実行中, 最近 —
//! and 最近 groups itself by project, because that is how work is remembered.

use rune::{El, col, el, row, spacer, text};
use rune_kit::{Button, ButtonVariant, Kit, Sidebar, SidebarHeader, SidebarRow, TextInput};

use crate::app::{AppState, InboxRow, OpsTab, Screen};
use crate::model::truncate;
use crate::tokens::{size, space};
use crate::view::widgets::{dot, local_time, relative_time};

pub fn sidebar(state: &AppState, k: &Kit) -> El {
    let header = col()
        .key("sidebar-header-block")
        .w_full()
        .gap(space::SM)
        .child(
            row()
                .w_full()
                .gap(space::SM)
                .center_y()
                .child(
                    text("PiNest")
                        .font(k.ty.ui_medium)
                        .color(k.c.text_base)
                        .grow(1.0),
                )
                .child(
                    Button::new("+ 新規")
                        .variant(ButtonVariant::Neutral)
                        .on_press(|s: &mut AppState| s.open_new_session())
                        .build(k)
                        .key("new-session"),
                ),
        )
        .child(
            TextInput::new(&state.inbox_query)
                .placeholder("セッションを検索")
                .on_edit(|s: &mut AppState| &mut s.inbox_query)
                .on_submit(|s: &mut AppState, tx| s.set_inbox_query(tx))
                .build(k)
                .key("inbox-search"),
        )
        .child(nav_ops(state, k))
        .child(filters(state, k));

    let sidebar = Sidebar::new()
        .row_height(size::ROW_LIST)
        .header(header)
        .footer(footer(state, k));

    let build = |s: &AppState, index: usize| build_row(s, index);
    sidebar
        .virtual_rows(
            state.inbox.len(),
            |s: &AppState, index| match s.inbox.get(index) {
                Some(InboxRow::Section { title, .. }) => format!("sec:{title}").into(),
                Some(InboxRow::Project { name, .. }) => format!("proj:{name}").into(),
                Some(InboxRow::Session(session)) => s
                    .sessions
                    .get(*session)
                    .map(|session| format!("s:{}", session.session_id))
                    .unwrap_or_else(|| format!("s:missing:{index}"))
                    .into(),
                None => format!("row:{index}").into(),
            },
            build,
        )
        .build(k)
}

/// 運用 is a place, not a tab: nodes, meta runs and Memory belong to the Hub,
/// not to the session in front of you. It sits above the inbox because it is
/// about the whole installation.
fn nav_ops(state: &AppState, k: &Kit) -> El {
    let selected = state.screen == Screen::Ops;
    let waiting = state.needs_human_count();
    let mut line = row()
        .key("inbox-ops")
        .w_full()
        .h(size::ROW_LIST + 2.0)
        .px(space::SM)
        .gap(space::SM)
        .center_y()
        .radius(k.radius.sm)
        .fill(if selected { k.c.pressed } else { k.c.page })
        .hover_fill(k.c.hover)
        .on_press_tx(|s: &mut AppState, tx| s.open_ops(OpsTab::Overview, tx))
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
        line = line.child(
            row()
                .key("ops-waiting")
                .h(17.0)
                .px(space::XS + 1.0)
                .center()
                .radius(k.radius.xs)
                .fill(k.c.warning.bg)
                .child(
                    text(waiting.to_string())
                        .font(k.ty.small)
                        .color(k.c.warning.fg),
                ),
        );
    }
    line
}

fn filters(state: &AppState, k: &Kit) -> El {
    let mut chips = row().w_full().gap(space::XS).flex_wrap().pb(space::XS);
    let total = state.node_session_count(None);
    let all_selected = state.node_filter.is_none();
    chips = chips.child(chip(
        format!("すべて {total}"),
        all_selected,
        k,
        {
            move |s: &mut AppState, tx| {
                s.set_node_filter(None, tx);
                s.select_first_visible(tx);
            }
        },
        "filter-all",
    ));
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
        let count = state.node_session_count(Some(&node_id));
        let selected = state.node_filter.as_deref() == Some(node_id.as_str());
        let label = format!("{} {count}", truncate(&node_id, 12));
        let id = node_id.clone();
        chips = chips.child(chip(
            label,
            selected,
            k,
            move |s: &mut AppState, tx| {
                let next = if s.node_filter.as_deref() == Some(id.as_str()) {
                    None
                } else {
                    Some(id.clone())
                };
                s.set_node_filter(next, tx);
                s.select_first_visible(tx);
            },
            &format!("filter-{node_id}"),
        ));
    }
    chips
}

fn chip(
    label: String,
    selected: bool,
    k: &Kit,
    on_press: impl Fn(&mut AppState, &mut rune::Tx) + 'static,
    key: &str,
) -> El {
    row()
        .key(key.to_owned())
        .h(size::ROW_GROUP)
        .px(space::SM)
        .center_y()
        .radius(k.radius.xs)
        .fill(if selected { k.c.layer_03 } else { k.c.layer_01 })
        .border(
            size::HAIRLINE,
            if selected {
                k.c.border_focus
            } else {
                k.c.border_base
            },
        )
        .child(text(label).font(k.ty.small).color(if selected {
            k.c.text_base
        } else {
            k.c.text_muted
        }))
        .on_press_tx(on_press)
}

fn build_row(state: &AppState, index: usize) -> El {
    let k = rune_theme_opencode::kit(true);
    let k = &k;
    let Some(entry) = state.inbox.get(index) else {
        return el().h(0.0);
    };
    match entry {
        InboxRow::Section { title, count } => SidebarHeader::new(*title)
            .count(*count)
            .build(k)
            .key(format!("sec:{title}")),
        InboxRow::Project { name, count } => row()
            .key(format!("proj:{name}"))
            .w_full()
            .h(size::ROW_GROUP)
            .px(space::SM + 2.0)
            .gap(space::SM)
            .center_y()
            .child(
                text(truncate(name, 22))
                    .font(k.ty.small)
                    .color(k.c.text_faint)
                    .grow(1.0)
                    .truncate(),
            )
            .child(
                text(count.to_string())
                    .font(k.ty.small)
                    .color(k.c.text_faint),
            ),
        InboxRow::Session(session_index) => {
            let Some(session) = state.sessions.get(*session_index) else {
                return el().h(0.0);
            };
            session_row(state, session, k)
        }
    }
}

fn session_row(state: &AppState, session: &crate::model::SessionSummary, k: &Kit) -> El {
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

    let lead = if needs_human || status == "needs_human" {
        dot(k.c.warning.fg)
    } else if running {
        rune_kit::Spinner::new()
            .size(10.0)
            .color(k.c.text_accent)
            .build(k)
    } else {
        el().w(0.0).h(0.0)
    };
    let meta = if needs_human || status == "needs_human" || running {
        relative_time(&session.updated_at, state.now)
    } else {
        local_time(&session.updated_at)
    };
    // One line per row: the section already says why it waits, and a second
    // line would halve how many sessions the window can show.
    let title = state.session_title(session);
    let session_id = session.session_id.clone();
    let mut row_ = SidebarRow::new(truncate(&title, 42))
        .height(size::ROW_LIST)
        .detail(meta)
        .selected(selected)
        .on_select(move |s: &mut AppState, tx| s.select_session(session_id.clone(), tx));
    if needs_human || running {
        row_ = row_.avatar(lead);
    }
    row_.build(k).key(format!("s:{}", session.session_id))
}

fn footer(state: &AppState, k: &Kit) -> El {
    row()
        .key("sidebar-footer")
        .w_full()
        .gap(space::SM)
        .center_y()
        .child(dot(match &state.connection {
            crate::app::Connection::Ready => k.c.success.fg,
            crate::app::Connection::Connecting | crate::app::Connection::Initializing => {
                k.c.warning.fg
            }
            crate::app::Connection::Error(_) => k.c.danger.fg,
            crate::app::Connection::Disconnected => k.c.text_faint,
        }))
        .child(
            text(crate::view::connection_text(state))
                .font(k.ty.small)
                .color(k.c.text_faint)
                .grow(1.0)
                .truncate(),
        )
        .child(spacer())
        .child(
            Button::new("設定")
                .variant(ButtonVariant::Ghost)
                .on_press(|s: &mut AppState| s.open_settings())
                .build(k)
                .key("settings"),
        )
}
