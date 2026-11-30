//! The window: sidebar, transcript, composer and dialogs.

use rune::{Cx, El, GrowthSpec, ScrollSpec, col, el, row, spacer, text};
use rune_kit::{
    Button, ButtonVariant, Card, Collapsible, Kit, Markdown, Sidebar, SidebarRow, SidebarSection,
    SplitView, Switch, TextArea, TextInput,
};

use crate::app::{AppState, Connection, NewSessionDialog};
use crate::model::{
    ItemKind, NeedsHumanInfo, SessionSummary, SteeringEvidence, TimelineItem, ToolStatus, short_id,
    tool_summary, truncate,
};

pub fn view(state: &AppState, _cx: &mut Cx<AppState>) -> El {
    let k = rune_theme_opencode::kit(true);
    let mut layer = Vec::new();
    let body = if state.show_settings {
        settings_view(state, k)
    } else {
        main_view(state, k, &mut layer)
    };
    if let Some((title, body)) = &state.toast {
        let toast = rune_kit::Toast::new("pinest-toast", title.clone())
            .description(body.clone())
            .closable()
            .on_close(|s: &mut AppState| s.dismiss_toast())
            .build(k);
        layer.push(rune_kit::ToastRegion::new().toast(toast).build(k));
    }
    rune_kit::root(body, layer)
}

fn main_view(state: &AppState, k: &Kit, layer: &mut Vec<El>) -> El {
    let sidebar = sidebar(state, k);
    let main = col()
        .key("main-pane")
        .w_full()
        .h_full()
        .min_h(0.0)
        .fill(k.c.page)
        .child(main_header(state, k))
        .child(connection_banner(state, k))
        .child(session_banner(state, k))
        .child(last_error_banner(state, k))
        .child(timeline(state, k))
        .child(composer(state, k))
        .child(status_bar(state, k));

    if let Some(dialog) = &state.new_session {
        let mut view = DialogView;
        view.new_session(state, dialog, k, layer);
    }
    if let Some(evidence) = &state.evidence {
        DialogView.evidence(state, evidence, k, layer);
    }

    SplitView::new(main)
        .sidebar(&state.pane, |s: &mut AppState| &mut s.pane, sidebar)
        .build(k)
}

struct DialogView;

impl DialogView {
    fn new_session(
        &mut self,
        state: &AppState,
        dialog: &NewSessionDialog,
        k: &Kit,
        layer: &mut Vec<El>,
    ) {
        let mut body = col().w_full().gap(12.0);
        body = body.child(
            text("ノードを選択")
                .font(k.ty.small_medium)
                .color(k.c.text_muted),
        );
        let mut node_rows = row().w_full().gap(8.0).flex_wrap();
        for node in &state.nodes {
            let selected = dialog.node_id.as_deref() == Some(node.node_id.as_str());
            let label = format!(
                "{} · {}",
                short_id(&node.node_id),
                if node.online { "online" } else { "offline" }
            );
            let node_id = node.node_id.clone();
            let mut button = Button::new(label)
                .variant(if selected {
                    ButtonVariant::Contrast
                } else {
                    ButtonVariant::Outline
                })
                .disabled(!node.online)
                .on_press(move |s: &mut AppState| {
                    let project_id = s
                        .nodes
                        .iter()
                        .find(|node| node.node_id == node_id)
                        .and_then(|node| {
                            node.projects
                                .iter()
                                .find(|project| project.local_path.is_some())
                                .map(|project| project.project_id.clone())
                        });
                    if let Some(dialog) = s.new_session.as_mut() {
                        dialog.node_id = Some(node_id.clone());
                        dialog.project_id = project_id;
                        dialog.use_custom = false;
                        dialog.error = None;
                    }
                });
            if !node.online {
                button = button.disabled(true);
            }
            node_rows = node_rows.child(button.build(k));
        }
        body = body.child(node_rows);

        if let Some(node) = dialog
            .node_id
            .as_deref()
            .and_then(|node_id| state.nodes.iter().find(|node| node.node_id == node_id))
        {
            body = body.child(
                text("プロジェクト")
                    .font(k.ty.small_medium)
                    .color(k.c.text_muted),
            );
            let mut project_rows = col().w_full().gap(4.0);
            for project in node
                .projects
                .iter()
                .filter(|project| project.local_path.is_some())
            {
                let selected = !dialog.use_custom
                    && dialog.project_id.as_deref() == Some(project.project_id.as_str());
                let name = state
                    .project_name(Some(&project.project_id))
                    .unwrap_or_else(|| short_id(&project.project_id));
                let path = project.local_path.clone().unwrap_or_default();
                let project_id = project.project_id.clone();
                let row = row()
                    .key(format!("new-project-{}", project.project_id))
                    .w_full()
                    .h(38.0)
                    .px(10.0)
                    .gap(8.0)
                    .center_y()
                    .radius(6.0)
                    .fill(if selected { k.c.layer_03 } else { k.c.layer_01 })
                    .border(
                        0.5,
                        if selected {
                            k.c.border_focus
                        } else {
                            k.c.border_base
                        },
                    )
                    .child(text(name).font(k.ty.ui).color(k.c.text_base))
                    .child(spacer())
                    .child(
                        text(truncate(&path, 44))
                            .font(k.ty.small)
                            .color(k.c.text_faint),
                    )
                    .on_press(move |s: &mut AppState| {
                        if let Some(dialog) = s.new_session.as_mut() {
                            dialog.project_id = Some(project_id.clone());
                            dialog.use_custom = false;
                            dialog.error = None;
                        }
                    });
                project_rows = project_rows.child(row);
            }
            body = body.child(project_rows);
            body = body.child(
                row().w_full().gap(8.0).center_y().child(
                    Switch::new(dialog.use_custom)
                        .label("カスタムパスを使う")
                        .on_toggle(|s: &mut AppState| {
                            if let Some(dialog) = s.new_session.as_mut() {
                                dialog.use_custom = !dialog.use_custom;
                                dialog.project_id = None;
                            }
                        })
                        .build(k),
                ),
            );
            if dialog.use_custom {
                body = body.child(
                    TextInput::new(&dialog.custom_path)
                        .label("Working directory")
                        .placeholder("C:\\work\\pinest")
                        .on_edit(|s: &mut AppState| {
                            &mut s
                                .new_session
                                .as_mut()
                                .expect("new session dialog")
                                .custom_path
                        })
                        .build(k),
                );
            }
        }

        if let Some(error) = &dialog.error {
            body = body.child(text(error).font(k.ty.small).color(k.c.danger.fg));
        }
        body = body.child(
            row()
                .w_full()
                .gap(8.0)
                .justify_end()
                .child(
                    Button::new("キャンセル")
                        .variant(ButtonVariant::Ghost)
                        .on_press(|s: &mut AppState| s.new_session = None)
                        .build(k),
                )
                .child(
                    Button::new(if dialog.creating {
                        "作成中…"
                    } else {
                        "セッションを作成"
                    })
                    .variant(ButtonVariant::Submit)
                    .disabled(dialog.creating)
                    .on_press(|s: &mut AppState| s.create_session())
                    .build(k),
                ),
        );

        rune_kit::Dialog::new("new-session", "新規セッション")
            .description("Hub に登録済みのプロジェクト、またはノード上の絶対パスを選びます。")
            .width(620.0)
            .open(true)
            .child(body)
            .on_close(|s: &mut AppState| s.new_session = None)
            .build(k, layer);
    }

    fn evidence(
        &mut self,
        _state: &AppState,
        evidence: &crate::app::EvidenceDetail,
        k: &Kit,
        layer: &mut Vec<El>,
    ) {
        let body = col()
            .w_full()
            .gap(8.0)
            .child(
                text(&evidence.event_id)
                    .font(k.ty.mono)
                    .color(k.c.text_muted)
                    .selectable(true),
            )
            .child(
                text(&evidence.quote)
                    .font(k.ty.body)
                    .color(k.c.text_base)
                    .selectable(true)
                    .w_full(),
            );
        rune_kit::Dialog::new("evidence", "根拠イベント")
            .width(620.0)
            .open(true)
            .child(body)
            .on_close(|s: &mut AppState| s.evidence = None)
            .build(k, layer);
    }
}

fn settings_view(state: &AppState, k: &Kit) -> El {
    let card = col()
        .key("settings-card")
        .w(620.0)
        .padding(24.0)
        .gap(14.0)
        .radius(k.radius.lg)
        .fill(k.c.surface_base)
        .border(1.0, k.c.border_base)
        .child(
            text("PiNest に接続")
                .font(k.ty.ui_medium)
                .color(k.c.text_base),
        )
        .child(
            text("Hub の UI トークンには hub:ui スコープが必要です。")
                .font(k.ty.small)
                .color(k.c.text_muted),
        )
        .child(
            TextInput::new(&state.hub_url_input)
                .label("Hub URL")
                .placeholder("http://127.0.0.1:8080")
                .on_edit(|s: &mut AppState| &mut s.hub_url_input)
                .build(k),
        )
        .child(
            TextInput::new(&state.token_input)
                .label("UI token")
                .placeholder("Bearer token")
                .secure()
                .on_edit(|s: &mut AppState| &mut s.token_input)
                .build(k),
        );

    let mut card = card;
    if let Some(error) = &state.connect_error {
        card = card.child(text(error).font(k.ty.small).color(k.c.danger.fg));
    }
    if let Some(warning) = &state.token_warning {
        card = card.child(text(warning).font(k.ty.small).color(k.c.warning.fg));
    }
    if let Some(error) = &state.last_error {
        card = card.child(text(error).font(k.ty.small).color(k.c.danger.fg));
    }
    card = card
        .child(
            row()
                .w_full()
                .gap(8.0)
                .justify_between()
                .child(
                    Button::new("保存済みトークンを削除")
                        .variant(ButtonVariant::Outline)
                        .on_press(|s: &mut AppState| s.forget_saved_token())
                        .build(k),
                )
                .child(
                    Button::new(if state.connection == Connection::Connecting {
                        "接続中…"
                    } else {
                        "接続"
                    })
                    .variant(ButtonVariant::Submit)
                    .on_press_tx(|s: &mut AppState, tx| s.connect_from_settings(tx))
                    .build(k),
                ),
        )
        .child(
            row().w_full().gap(8.0).center_y().child(
                Switch::new(state.show_silent)
                    .label("silent な Proxy 判定も表示")
                    .on_toggle_tx(|s: &mut AppState, tx| {
                        let next = !s.show_silent;
                        s.set_show_silent(next, tx);
                    })
                    .build(k),
            ),
        )
        .child(
            text("CLI > 環境変数 > ~/.pi-nest/runtime-env.json > 保存済み設定 の順で読みます。")
                .font(k.ty.small)
                .color(k.c.text_faint),
        );

    if state.connection != Connection::Disconnected {
        card = card.child(
            Button::new("設定を閉じる")
                .variant(ButtonVariant::Outline)
                .on_press(|s: &mut AppState| s.close_settings())
                .build(k),
        );
    }

    col().w_full().h_full().center().fill(k.c.page).child(card)
}

fn sidebar(state: &AppState, k: &Kit) -> El {
    let online = state.nodes.iter().filter(|node| node.online).count();
    let header = row()
        .key("sidebar-header")
        .w_full()
        .gap(8.0)
        .center_y()
        .child(
            col()
                .grow(1.0)
                .shrink()
                .gap(1.0)
                .child(text("PiNest").font(k.ty.ui_medium).color(k.c.text_base))
                .child(
                    text(format!(
                        "{online} online · {} sessions",
                        state.sessions.len()
                    ))
                    .font(k.ty.small)
                    .color(k.c.text_faint),
                ),
        )
        .child(
            Button::new("+ 新規")
                .variant(ButtonVariant::Neutral)
                .on_press(|s: &mut AppState| s.open_new_session())
                .build(k)
                .key("new-session"),
        );

    let mut node_rows: Vec<El> = state
        .nodes
        .iter()
        .map(|node| {
            let selected = state.node_filter.as_deref() == Some(node.node_id.as_str());
            let node_id = node.node_id.clone();
            let dot = el().size(7.0, 7.0).radius(3.5).fill(if node.online {
                k.c.success.fg
            } else {
                k.c.text_faint
            });
            let label = short_id(&node.node_id);
            let subtitle = format!(
                "{} · {} projects · {}",
                node.host_os,
                node.projects.len(),
                if node.online { "online" } else { "offline" }
            );
            SidebarRow::new(label)
                .height(42.0)
                .subtitle(subtitle)
                .status(rune_kit::shell::RowStatus::Other(dot))
                .selected(selected)
                .on_select(move |s: &mut AppState, tx| {
                    let next = if s.node_filter.as_deref() == Some(node_id.as_str()) {
                        None
                    } else {
                        Some(node_id.clone())
                    };
                    s.set_node_filter(next, tx);
                })
                .build(k)
                .key(format!("node-{}", node.node_id))
        })
        .collect();

    // Sessions can outlive a Hub restart or refer to a node that never came
    // back. Keep them reachable instead of silently dropping their node.
    let known: std::collections::HashSet<&str> = state
        .nodes
        .iter()
        .map(|node| node.node_id.as_str())
        .collect();
    let mut unknown: Vec<&str> = state
        .sessions
        .iter()
        .map(|session| session.node_id.as_str())
        .filter(|node_id| !node_id.is_empty() && !known.contains(node_id))
        .collect();
    unknown.sort_unstable();
    unknown.dedup();
    for node_id in unknown {
        let node_id_owned = node_id.to_owned();
        let selected = state.node_filter.as_deref() == Some(node_id);
        let dot = el().size(7.0, 7.0).radius(3.5).fill(k.c.text_faint);
        node_rows.push(
            SidebarRow::new(format!("{} (unknown)", short_id(node_id)))
                .height(42.0)
                .subtitle("unknown node · offline".to_owned())
                .status(rune_kit::shell::RowStatus::Other(dot))
                .selected(selected)
                .on_select(move |s: &mut AppState, tx| {
                    let next = if s.node_filter.as_deref() == Some(node_id_owned.as_str()) {
                        None
                    } else {
                        Some(node_id_owned.clone())
                    };
                    s.set_node_filter(next, tx);
                })
                .build(k)
                .key(format!("node-unknown-{node_id}")),
        );
    }

    let mut sections = vec![
        SidebarHeaderBlock::new("Nodes", node_rows),
        SidebarHeaderBlock::new(
            "Sessions",
            state
                .visible_sessions()
                .into_iter()
                .map(|session| session_row(state, session, k))
                .collect(),
        ),
    ];
    if state.mode.desktop() {
        sections.push(SidebarHeaderBlock::plain(
            "Local node",
            vec![local_node_row(state, k)],
        ));
    }
    sections.push(SidebarHeaderBlock::plain(
        "Observer",
        vec![
            row().w_full().px(8.0).py(6.0).center_y().child(
                Switch::new(state.show_silent)
                    .label("silent ログ")
                    .on_toggle_tx(|s: &mut AppState, tx| {
                        let next = !s.show_silent;
                        s.set_show_silent(next, tx);
                    })
                    .build(k),
            ),
        ],
    ));

    let mut sidebar = Sidebar::new().row_height(46.0).header(header).footer(
        row()
            .w_full()
            .gap(8.0)
            .center_y()
            .child(connection_dot(state, k))
            .child(
                text(connection_text(state))
                    .font(k.ty.small)
                    .color(k.c.text_faint),
            )
            .child(spacer())
            .child(
                Button::new("設定")
                    .variant(ButtonVariant::Ghost)
                    .on_press(|s: &mut AppState| s.open_settings())
                    .build(k)
                    .key("settings"),
            ),
    );
    for section in sections {
        let mut built = SidebarSection::new(section.title).rows(section.rows);
        if let Some(count) = section.count {
            built = built.count(count);
        }
        sidebar = sidebar.section(built);
    }
    sidebar.build(k)
}

fn local_node_row(state: &AppState, k: &Kit) -> El {
    let status = &state.local_node_status;
    let color = match status {
        crate::local_node::LocalNodeStatus::Running { .. } => k.c.success.fg,
        crate::local_node::LocalNodeStatus::Starting => k.c.text_accent,
        crate::local_node::LocalNodeStatus::Backoff { .. }
        | crate::local_node::LocalNodeStatus::Waiting(_) => k.c.warning.fg,
        crate::local_node::LocalNodeStatus::Failed(_) => k.c.danger.fg,
        crate::local_node::LocalNodeStatus::Disabled(_)
        | crate::local_node::LocalNodeStatus::Stopping => k.c.text_faint,
    };
    let dot = el().size(7.0, 7.0).radius(3.5).fill(color);
    let restart = status.can_restart();
    let summary = truncate(&status.summary(), 44);
    let mut row = row()
        .key("local-node")
        .w_full()
        .px(8.0)
        .py(6.0)
        .gap(8.0)
        .center_y()
        .child(dot)
        .child(
            col()
                .grow(1.0)
                .shrink()
                .gap(1.0)
                .child(text("pi-node").font(k.ty.ui_medium).color(k.c.text_base))
                .child(text(summary).font(k.ty.small).color(k.c.text_faint)),
        );
    if restart {
        row = row.child(
            Button::new("再起動")
                .variant(ButtonVariant::Ghost)
                .on_press(|s: &mut AppState| s.restart_local_node())
                .build(k)
                .key("local-node-restart"),
        );
    }
    row
}

struct SidebarHeaderBlock {
    title: &'static str,
    rows: Vec<El>,
    count: Option<usize>,
}

impl SidebarHeaderBlock {
    fn new(title: &'static str, rows: Vec<El>) -> SidebarHeaderBlock {
        SidebarHeaderBlock {
            title,
            count: Some(rows.len()),
            rows,
        }
    }

    fn plain(title: &'static str, rows: Vec<El>) -> SidebarHeaderBlock {
        SidebarHeaderBlock {
            title,
            rows,
            count: None,
        }
    }
}

fn session_row(state: &AppState, session: &SessionSummary, k: &Kit) -> El {
    let selected = state.selected.as_deref() == Some(session.session_id.as_str());
    let title = state.session_title(session);
    let subtitle = state.session_subtitle(session);
    let session_id = session.session_id.clone();
    // Local turn state is more immediate than the three-second list poll.
    let (status, needs_human) = state
        .data
        .get(&session.session_id)
        .map(|data| (data.summary.status.as_str(), data.summary.needs_human))
        .unwrap_or((session.status.as_str(), session.needs_human));
    SidebarRow::new(title)
        .height(52.0)
        .subtitle(subtitle)
        .detail(local_time(&session.updated_at))
        .selected(selected)
        .trailing(status_chip(status, needs_human, k))
        .on_select(move |s: &mut AppState, tx| {
            s.select_session(session_id.clone(), tx);
        })
        .build(k)
        .key(format!("session-{}", session.session_id))
}

fn connection_dot(state: &AppState, k: &Kit) -> El {
    let color = match &state.connection {
        Connection::Ready => k.c.success.fg,
        Connection::Connecting | Connection::Initializing => k.c.warning.fg,
        Connection::Error(_) => k.c.danger.fg,
        Connection::Disconnected => k.c.text_faint,
    };
    el().size(7.0, 7.0).radius(3.5).fill(color)
}

fn connection_text(state: &AppState) -> String {
    match &state.connection {
        Connection::Ready => "connected".to_owned(),
        Connection::Connecting => "reconnecting…".to_owned(),
        Connection::Initializing => "initializing…".to_owned(),
        Connection::Error(error) => format!("error: {}", truncate(error, 32)),
        Connection::Disconnected => "offline".to_owned(),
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
        subtitle = format!(
            "{project} · {node} · {}",
            summary
                .cwd
                .as_deref()
                .map(|cwd| truncate(cwd, 52))
                .unwrap_or_else(|| "no cwd".to_owned())
        );
    }

    let mut actions = row().gap(6.0).center_y();
    let status_source = data.map(|data| &data.summary).or(summary);
    if let Some(summary) = status_source {
        actions = actions.child(status_chip(&summary.status, summary.needs_human, k));
    }
    if let Some(data) = data
        && !data.closed
        && data.cwd.is_some()
    {
        actions = actions.child(
            Button::new("再開")
                .variant(ButtonVariant::Outline)
                .disabled(data.running || data.summary.status == "active")
                .on_press_tx(|s: &mut AppState, tx| s.resume_selected(tx))
                .build(k)
                .key("resume"),
        );
    }
    actions = actions.child(
        Button::new("設定")
            .variant(ButtonVariant::Ghost)
            .on_press(|s: &mut AppState| s.open_settings())
            .build(k),
    );

    col()
        .key("main-header")
        .w_full()
        .h(62.0)
        .px(18.0)
        .py(10.0)
        .gap(2.0)
        .justify_center()
        .fill(k.c.bg_base)
        .border(0.5, k.c.border_base)
        .child(
            row()
                .w_full()
                .gap(10.0)
                .center_y()
                .child(
                    col()
                        .grow(1.0)
                        .shrink()
                        .gap(2.0)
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

fn connection_banner(state: &AppState, k: &Kit) -> El {
    match &state.connection {
        Connection::Ready => el().h(0.0),
        Connection::Disconnected => el().h(0.0),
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

fn banner_row(message: &str, fg: rune::Color, bg: rune::Color, k: &Kit) -> El {
    row()
        .w_full()
        .h(30.0)
        .px(16.0)
        .center_y()
        .fill(bg)
        .child(text(message).font(k.ty.small).color(fg))
}

fn session_banner(state: &AppState, k: &Kit) -> El {
    let Some(data) = state.selected_data() else {
        return el().h(0.0);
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
            .px(16.0)
            .py(6.0)
            .gap(8.0)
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
    el().h(0.0)
}

fn last_error_banner(state: &AppState, k: &Kit) -> El {
    let Some(error) = &state.last_error else {
        return el().h(0.0);
    };
    row()
        .key("last-error")
        .w_full()
        .min_h(30.0)
        .px(16.0)
        .py(4.0)
        .gap(8.0)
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
        .px(16.0)
        .py(10.0)
        .gap(6.0)
        .fill(k.c.warning.bg)
        .border(1.0, k.c.warning.border)
        .child(
            row()
                .w_full()
                .gap(8.0)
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
        let mut options = row().w_full().gap(6.0).flex_wrap();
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
        body = body.child(evidence_row(&info.evidence, k));
    }
    body
}

fn timeline(state: &AppState, k: &Kit) -> El {
    let Some(data) = state.selected_data() else {
        return col()
            .key("timeline-empty")
            .w_full()
            .grow(1.0)
            .min_h(0.0)
            .center()
            .gap(10.0)
            .child(
                text("セッションを選択してください")
                    .font(k.ty.body)
                    .color(k.c.text_muted),
            )
            .child(
                Button::new("新規セッション")
                    .variant(ButtonVariant::Submit)
                    .on_press(|s: &mut AppState| s.open_new_session())
                    .build(k),
            );
    };
    if data.loading && data.items.is_empty() && data.live_len() == 0 {
        return col()
            .key("timeline-loading")
            .w_full()
            .grow(1.0)
            .min_h(0.0)
            .center()
            .child(
                text("イベント履歴を読み込んでいます…")
                    .font(k.ty.body)
                    .color(k.c.text_muted),
            );
    }
    if data.render_count() == 0 {
        return col()
            .key("timeline-empty-session")
            .w_full()
            .grow(1.0)
            .min_h(0.0)
            .center()
            .gap(6.0)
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

    let count = data.render_count();
    let version = data.structure_version;
    col()
        .key("timeline-scroll")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .scroll(ScrollSpec::stick_bottom())
        .child(
            col()
                .key("timeline-rows")
                .w_full()
                .growth(GrowthSpec::default())
                .virtual_rows(
                    count,
                    92.0,
                    |s: &AppState, index| {
                        s.selected_data()
                            .map(|data| data.render_key(index))
                            .unwrap_or_else(|| format!("missing-{index}"))
                            .into()
                    },
                    |s: &AppState, index| render_timeline_item(s, index),
                )
                .virtual_rows_version(version),
        )
}

fn render_timeline_item(state: &AppState, index: usize) -> El {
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
            let mut accent = k.c.border_base;
            if *steer {
                accent = k.c.warning.border;
            }
            let label = if *steer {
                "あなた · steer"
            } else {
                "あなた"
            };
            let mut bubble = col()
                .key(format!("{key}:bubble"))
                .w(560.0)
                .padding(12.0)
                .gap(6.0)
                .radius(12.0)
                .fill(if *steer { k.c.warning.bg } else { k.c.layer_02 })
                .border(if *steer { 1.0 } else { 0.5 }, accent)
                .child(
                    row()
                        .gap(6.0)
                        .center_y()
                        .child(text(label).font(k.ty.small_medium).color(if *steer {
                            k.c.warning.fg
                        } else {
                            k.c.text_muted
                        }))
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
            row().key(key).w_full().pb(8.0).justify_end().child(bubble)
        }
        ItemKind::AssistantText {
            text: body,
            streaming,
        } => col().key(key).w_full().pb(12.0).child(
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
                "Thinking (redacted)".to_owned()
            } else {
                format!("Thinking · {} chars", body.chars().count())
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
        } => tool_card(state, &item, name, args, *status, output, *is_error, k),
        ItemKind::Proxy { info } => {
            if info.decision == "silent" && !state.show_silent {
                el().key(item.id.clone()).h(0.0)
            } else {
                proxy_card(state, &item, info, k)
            }
        }
        ItemKind::NeedsHuman { info, .. } => needs_human_card(state, info, &item, k),
        ItemKind::System { kind, text: body } => system_row(kind, body, &item, k),
        ItemKind::Error { text: body } => col()
            .key(item.id.clone())
            .w_full()
            .pb(8.0)
            .padding(10.0)
            .gap(4.0)
            .radius(8.0)
            .fill(k.c.danger.bg)
            .border(0.5, k.c.danger.border)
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

#[allow(clippy::too_many_arguments)]
fn tool_card(
    state: &AppState,
    item: &TimelineItem,
    name: &str,
    args: &serde_json::Value,
    status: ToolStatus,
    output: &str,
    is_error: bool,
    k: &Kit,
) -> El {
    let open = state.is_tool_open(&item.id);
    let color = match status {
        ToolStatus::Running => k.c.text_accent,
        ToolStatus::Completed => k.c.success.fg,
        ToolStatus::Failed => k.c.danger.fg,
        ToolStatus::Unknown => k.c.text_faint,
    };
    let summary = tool_summary(name, args);
    let key = item.id.clone();
    let mut card = col()
        .key(item.id.clone())
        .w_full()
        .padding(10.0)
        .gap(6.0)
        .radius(8.0)
        .fill(k.c.layer_01)
        .border(
            0.5,
            if is_error {
                k.c.danger.border
            } else {
                k.c.border_base
            },
        )
        .on_press({
            let key = key.clone();
            move |s: &mut AppState| s.toggle_tool(key.clone())
        })
        .child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(text(name).font(k.ty.small_medium).color(k.c.text_base))
                .child(
                    text(if summary.is_empty() {
                        "tool".to_owned()
                    } else {
                        summary
                    })
                    .font(k.ty.small)
                    .color(k.c.text_muted)
                    .truncate(),
                )
                .child(spacer())
                .child(text(status.label()).font(k.ty.small).color(color))
                .child(
                    text(if open { "閉じる" } else { "詳細" })
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                ),
        );
    if open {
        let args_text = serde_json::to_string_pretty(args).unwrap_or_else(|_| args.to_string());
        card = card.child(
            text("Arguments")
                .font(k.ty.small_medium)
                .color(k.c.text_faint),
        );
        card = card.child(
            text(truncate(&args_text, 4000))
                .font(k.ty.mono)
                .color(k.c.text_muted)
                .w_full()
                .wrap_anywhere(),
        );
        if !output.is_empty() {
            card = card.child(text("Output").font(k.ty.small_medium).color(k.c.text_faint));
            card = card.child(
                text(truncate(output, 16000))
                    .font(k.ty.mono)
                    .color(if is_error {
                        k.c.danger.fg
                    } else {
                        k.c.text_base
                    })
                    .w_full()
                    .wrap_anywhere(),
            );
        } else if status == ToolStatus::Running {
            card = card.child(text("実行中…").font(k.ty.small).color(k.c.text_muted));
        }
    }
    card
}

fn proxy_card(
    _state: &AppState,
    item: &TimelineItem,
    info: &crate::model::ProxyInfo,
    k: &Kit,
) -> El {
    let (border, label, ink) = match info.mode.as_str() {
        "shadow" => (k.c.border_strong, "Observer · shadow", k.c.text_muted),
        _ if info.decision == "needs_human" => {
            (k.c.warning.border, "Observer · needs_human", k.c.warning.fg)
        }
        _ => (k.c.border_focus, "Observer · steer", k.c.text_accent),
    };
    let mut card = col()
        .key(item.id.clone())
        .w_full()
        .padding(12.0)
        .gap(6.0)
        .radius(10.0)
        .fill(if info.mode == "shadow" {
            k.c.layer_01
        } else {
            k.c.layer_02
        })
        .border(if info.mode == "shadow" { 1.0 } else { 1.5 }, border)
        .child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(text(label).font(k.ty.small_medium).color(ink))
                .child(
                    text(format!("stage {}", info.stage))
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                )
                .child(if info.injected {
                    text("injected").font(k.ty.small).color(k.c.success.fg)
                } else {
                    el().w(0.0).h(0.0)
                })
                .child(spacer())
                .child(
                    text(format!("#{}", short_id(&info.event_id)))
                        .font(k.ty.mono)
                        .color(k.c.text_faint),
                ),
        );
    if let Some(content) = &info.content {
        card = card.child(Markdown::new(content.as_str()).selectable(true).build(k));
    }
    if let Some(summary) = &info.summary {
        card = card.child(text(summary).font(k.ty.body).color(k.c.text_base).w_full());
    }
    if !info.options.is_empty() {
        let mut options = col().w_full().gap(4.0);
        for (index, option) in info.options.iter().enumerate() {
            let option = option.clone();
            options = options.child(
                Button::new(truncate(option.as_str(), 64))
                    .variant(ButtonVariant::Outline)
                    .on_press(move |s: &mut AppState| s.insert_composer_text(&option))
                    .build(k)
                    .key(format!("{}:proxy-option:{index}", item.id)),
            );
        }
        card = card.child(options);
    }
    if let Some(reason) = &info.reason {
        card = card.child(text(reason).font(k.ty.small).color(k.c.text_muted).w_full());
    }
    if let Some(suppressed) = &info.suppressed {
        card = card.child(
            text(format!("suppressed: {suppressed}"))
                .font(k.ty.small)
                .color(k.c.text_faint),
        );
    }
    if !info.evidence.is_empty() {
        card = card.child(evidence_row(&info.evidence, k));
    }
    if !info.unit_ids.is_empty() {
        card = card.child(unit_row(&info.unit_ids, k));
    }
    card
}

fn needs_human_card(state: &AppState, info: &NeedsHumanInfo, item: &TimelineItem, k: &Kit) -> El {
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
        .padding(12.0)
        .gap(6.0)
        .radius(10.0)
        .fill(k.c.warning.bg)
        .border(1.0, k.c.warning.border)
        .child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(
                    text("needs_human")
                        .font(k.ty.small_medium)
                        .color(k.c.warning.fg),
                )
                .child(
                    text(format!("{} · {}", info.mode, truncate(&info.summary, 90)))
                        .font(k.ty.small)
                        .color(k.c.warning.fg),
                ),
        )
        .child(
            text(&info.summary)
                .font(k.ty.body)
                .color(k.c.text_base)
                .w_full(),
        );
    if !info.options.is_empty() {
        let mut options = col().w_full().gap(4.0);
        for (index, option) in info.options.iter().enumerate() {
            let option = option.clone();
            options = options.child(
                Button::new(option.clone())
                    .variant(ButtonVariant::Outline)
                    .on_press(move |s: &mut AppState| s.insert_composer_text(&option))
                    .build(k)
                    .key(format!("{}:option:{index}", item.id)),
            );
        }
        card = card.child(options);
    }
    if !info.evidence.is_empty() {
        card = card.child(evidence_row_raw(&info.evidence, k, &item.id));
    }
    if !info.unit_ids.is_empty() {
        card = card.child(unit_row(&info.unit_ids, k));
    }
    card
}

fn system_row(kind: &str, body: &str, item: &TimelineItem, k: &Kit) -> El {
    if kind == "compaction" || kind == "branch_summary" {
        return Card::new()
            .title(
                if kind == "compaction" {
                    "Context compacted"
                } else {
                    "Branch summary"
                },
                None,
            )
            .child(text(body).font(k.ty.small).color(k.c.text_muted).w_full())
            .build(k)
            .key(item.id.clone());
    }
    row()
        .key(item.id.clone())
        .w_full()
        .py(8.0)
        .justify_center()
        .child(text(body).font(k.ty.small).color(k.c.text_faint).w_full())
}

fn evidence_row(evidence: &[SteeringEvidence], k: &Kit) -> El {
    evidence_row_raw(evidence, k, "evidence")
}

fn evidence_row_raw(evidence: &[SteeringEvidence], k: &Kit, scope: &str) -> El {
    let mut chips = row().w_full().gap(4.0).flex_wrap();
    for (index, item) in evidence.iter().enumerate() {
        let event_id = item.event_id.clone();
        let quote = item.quote.clone();
        let chip = row()
            .key(format!("{scope}:evidence:{index}"))
            .h(22.0)
            .px(6.0)
            .gap(6.0)
            .center_y()
            .radius(4.0)
            .fill(k.c.layer_02)
            .border(0.5, k.c.border_base)
            .child(
                text(format!("#{}", short_id(&event_id)))
                    .font(k.ty.mono)
                    .color(k.c.text_muted),
            )
            .child(
                text(truncate(&quote, 64))
                    .font(k.ty.small)
                    .color(k.c.text_faint),
            )
            .on_press(move |s: &mut AppState| s.open_evidence(event_id.clone(), quote.clone()));
        chips = chips.child(chip);
    }
    chips
}

fn unit_row(ids: &[String], k: &Kit) -> El {
    let mut chips = row().w_full().gap(4.0).flex_wrap();
    for (index, id) in ids.iter().enumerate() {
        chips = chips.child(
            row()
                .key(format!("unit:{index}"))
                .h(20.0)
                .px(6.0)
                .center_y()
                .radius(4.0)
                .fill(k.c.layer_02)
                .child(
                    text(format!("unit {}", short_id(id)))
                        .font(k.ty.mono)
                        .color(k.c.text_faint),
                ),
        );
    }
    chips
}

fn local_time(ts: &str) -> String {
    chrono::DateTime::parse_from_rfc3339(ts)
        .map(|time| {
            time.with_timezone(&chrono::Local)
                .format("%H:%M")
                .to_string()
        })
        .unwrap_or_else(|_| {
            ts.get(11..16)
                .map(str::to_owned)
                .unwrap_or_else(|| "—".to_owned())
        })
}

fn status_chip(status: &str, needs_human: bool, k: &Kit) -> El {
    let (label, fill, ink, border) = if needs_human || status == "needs_human" {
        (
            "needs_human",
            k.c.danger.bg,
            k.c.danger.fg,
            k.c.danger.border,
        )
    } else {
        match status {
            "active" => ("active", k.c.bg_accent, k.c.text_contrast, k.c.bg_accent),
            "closed" => ("closed", k.c.layer_01, k.c.text_faint, k.c.border_base),
            _ => ("idle", k.c.layer_02, k.c.text_muted, k.c.border_base),
        }
    };
    row()
        .role("status")
        .label(label)
        .h(17.0)
        .px(5.0)
        .center()
        .radius(3.0)
        .fill(fill)
        .border(0.5, border)
        .child(text(label).font(k.ty.small).color(ink))
}

fn composer(state: &AppState, k: &Kit) -> El {
    let Some(data) = state.selected_data() else {
        return el().h(0.0);
    };
    let running = data.running;
    let closed = data.closed;
    let can_send = !closed && state.ws_ready();
    let send_label = if running { "停止" } else { "送信" };
    let button = if running {
        Button::new("停止")
            .variant(ButtonVariant::Danger)
            .on_press(|s: &mut AppState| s.cancel_turn())
            .build(k)
    } else {
        Button::new(send_label)
            .variant(ButtonVariant::Submit)
            .disabled(!can_send || state.draft.text.trim().is_empty())
            .on_press_tx(|s: &mut AppState, tx| s.send_current(tx))
            .build(k)
    };

    let hint = if closed {
        "このセッションは終了済みです。"
    } else if running {
        "Enter でステア / Shift+Enter で改行 / 停止ボタンでキャンセル"
    } else {
        "Enter で送信 / Shift+Enter で改行"
    };

    let mut box_ = col()
        .key("composer")
        .w_full()
        .padding(10.0)
        .gap(6.0)
        .radius(k.radius.lg)
        .fill(k.c.layer_01)
        .border(1.0, k.c.border_base)
        .child(
            TextArea::new(&state.draft)
                .plain()
                .auto_grow(1, 8)
                .width(None)
                .label("Message")
                .placeholder(if running {
                    "実行中です。追加の指示はステアとして送られます"
                } else {
                    "指示を入力…"
                })
                .on_edit(|s: &mut AppState| &mut s.draft)
                .read_only(closed)
                .on_submit(|s: &mut AppState, tx| s.send_current(tx))
                .trailing(button)
                .build(k)
                .key("composer-input"),
        )
        .child(
            row()
                .w_full()
                .gap(8.0)
                .center_y()
                .child(text(hint).font(k.ty.small).color(k.c.text_faint))
                .child(spacer())
                .child(
                    text(if closed {
                        "read-only"
                    } else if running {
                        "steering mode"
                    } else {
                        "prompt mode"
                    })
                    .font(k.ty.small)
                    .color(if running {
                        k.c.text_accent
                    } else {
                        k.c.text_faint
                    }),
                ),
        );
    if let Some(error) = &state.composer_error {
        box_ = box_.child(text(error).font(k.ty.small).color(k.c.danger.fg));
    }
    box_
}

fn status_bar(state: &AppState, k: &Kit) -> El {
    let (last, count) = state
        .selected_data()
        .map(|data| {
            (
                data.last_event_id
                    .as_deref()
                    .map(|id| format!("#{}", short_id(id)))
                    .unwrap_or_else(|| "—".to_owned()),
                data.render_count(),
            )
        })
        .unwrap_or_else(|| ("—".to_owned(), 0));
    row()
        .key("status-bar")
        .w_full()
        .h(26.0)
        .px(16.0)
        .gap(12.0)
        .center_y()
        .fill(k.c.bg_deep)
        .child(
            text(
                state
                    .endpoints
                    .as_ref()
                    .map(|e| e.http_base.as_str())
                    .unwrap_or("no hub"),
            )
            .font(k.ty.small)
            .color(k.c.text_faint),
        )
        .child(
            text(connection_text(state))
                .font(k.ty.small)
                .color(k.c.text_faint),
        )
        .child(
            text(if state.mode.desktop() {
                format!("node {}", state.local_node_status.summary())
            } else {
                String::new()
            })
            .font(k.ty.small)
            .color(k.c.text_faint),
        )
        .child(spacer())
        .child(
            text(format!("{count} items"))
                .font(k.ty.small)
                .color(k.c.text_faint),
        )
        .child(
            text(format!("last {last}"))
                .font(k.ty.mono)
                .color(k.c.text_faint),
        )
        .child(
            text(state.status_note.as_deref().unwrap_or(""))
                .font(k.ty.small)
                .color(k.c.text_muted),
        )
        .child(
            text(if state.ws_ready() {
                "WS ready"
            } else {
                "WS down"
            })
            .font(k.ty.small)
            .color(if state.ws_ready() {
                k.c.success.fg
            } else {
                k.c.text_faint
            }),
        )
}
