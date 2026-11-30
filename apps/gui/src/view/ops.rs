//! The ops screen: what the Hub and its nodes are actually doing.
//!
//! This screen is global, not project-scoped: node epochs and harness
//! revisions, the writer lock and fencing generation of running sessions, the
//! Memory each scope holds, and what the meta runner did and where its cursor
//! stands. It is reached from the sidebar, and from a session when that session
//! makes a question whose answer lives here — a judge that keeps failing, a
//! node whose probe is stale.
//!
//! Everything is read: no button here changes a node, a Memory unit or a run.

use rune::{El, ScrollSpec, col, row, spacer, text};
use rune_kit::{Kit, SegmentedControl};

use crate::app::{AppState, OpsTab};
use crate::model::{MemoryScope, MetaRun, truncate};
use crate::tokens::{measure, size, space};
use crate::view::widgets::{
    dot, kv, kv_mono, local_time, pane_title, relative_time, short_duration,
};

pub fn body(state: &AppState, k: &Kit) -> El {
    let node_id = state
        .ops_node
        .clone()
        .or_else(|| state.nodes.first().map(|node| node.node_id.clone()));
    col()
        .key("ops")
        .w_full()
        .h_full()
        .min_h(0.0)
        .child(header(state, k))
        .child(
            row()
                .w_full()
                .grow(1.0)
                .min_h(0.0)
                .child(content(state, k))
                .child(inspector(state, node_id.as_deref(), k)),
        )
}

fn header(state: &AppState, k: &Kit) -> El {
    let hub = state
        .endpoints
        .as_ref()
        .map(|endpoints| endpoints.http_base.clone())
        .unwrap_or_else(|| "no hub".to_owned());
    row()
        .key("ops-header")
        .w_full()
        .h(size::HEADER)
        .px(space::LG)
        .gap(space::MD)
        .center_y()
        .border(size::HAIRLINE, k.c.border_base)
        .child(text("運用").font(k.ty.body_medium).color(k.c.text_base))
        .child(text(hub).font(k.ty.mono).color(k.c.text_muted))
        .child(text("·").font(k.ty.small).color(k.c.text_faint))
        .child(
            text(crate::view::connection_text(state))
                .font(k.ty.small)
                .color(k.c.text_faint),
        )
        .child(spacer())
        .child(
            SegmentedControl::new(
                &["概要", "ノード", "meta", "Memory"],
                Some(ops_index(state.ops_tab)),
            )
            .as_tabs()
            .fit()
            .on_pick(|s: &mut AppState, index, tx| {
                let tab = match index {
                    0 => OpsTab::Overview,
                    1 => OpsTab::Nodes,
                    2 => OpsTab::Meta,
                    _ => OpsTab::Memory,
                };
                s.set_ops_tab(tab, tx);
            })
            .build(k)
            .key("ops-tabs"),
        )
}

fn ops_index(tab: OpsTab) -> usize {
    match tab {
        OpsTab::Overview => 0,
        OpsTab::Nodes => 1,
        OpsTab::Meta => 2,
        OpsTab::Memory => 3,
    }
}

fn content(state: &AppState, k: &Kit) -> El {
    let mut body = col()
        .key("ops-body")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .padding(space::LG)
        .gap(space::MD);
    if let Some(banner) = observer_banner(state, k) {
        body = body.child(banner);
    }
    body = match state.ops_tab {
        OpsTab::Overview => body
            .child(nodes_section(state, k))
            .child(meta_section(state, k))
            .child(memory_section(state, k))
            .child(writers_section(state, k)),
        OpsTab::Nodes => body
            .child(nodes_section(state, k))
            .child(probe_section(state, k)),
        OpsTab::Meta => body
            .child(cursor_section(state, k))
            .child(meta_section(state, k)),
        OpsTab::Memory => body
            .child(memory_section(state, k))
            .child(memory_units(state, k)),
    };
    col()
        .key("ops-scroll")
        .grow(1.0)
        .min_h(0.0)
        .scroll(ScrollSpec::default())
        .child(body)
}

/// A judge that fails the same way for several sessions is one problem, not
/// many: it is said once, with a way to the sessions it affects.
fn observer_banner(state: &AppState, k: &Kit) -> Option<El> {
    let mut failing: Vec<&crate::model::SessionSummary> = Vec::new();
    for session in &state.sessions {
        let failures = state
            .data
            .get(&session.session_id)
            .map(|data| data.stats().observer_failures)
            .unwrap_or(0);
        if failures > 0 {
            failing.push(session);
        }
    }
    if failing.is_empty() {
        return None;
    }
    let first = failing[0].session_id.clone();
    let text_ = if failing.len() == 1 {
        "observer の判定が 1 セッションで失敗しています".to_owned()
    } else {
        format!(
            "observer の判定が {} セッションで失敗しています（同じ原因なら 1 つの問題です）",
            failing.len()
        )
    };
    Some(
        row()
            .key("ops-observer-banner")
            .w_full()
            .min_h(28.0)
            .px(space::MD)
            .gap(space::SM)
            .center_y()
            .radius(k.radius.sm)
            .fill(k.c.warning.bg)
            .border(size::HAIRLINE, k.c.warning.border)
            .child(text(text_).font(k.ty.small).color(k.c.warning.fg).grow(1.0))
            .child(
                rune_kit::Button::new("該当セッションの軌跡へ")
                    .variant(rune_kit::ButtonVariant::Outline)
                    .on_press_tx(move |s: &mut AppState, tx| {
                        s.jump_to_trajectory(first.clone(), tx);
                    })
                    .build(k),
            ),
    )
}

fn nodes_section(state: &AppState, k: &Kit) -> El {
    let mut section = col().w_full().gap(space::XS).child(section_title(
        "ノード",
        &format!(
            "オンライン {}/{}",
            state.nodes.iter().filter(|node| node.online).count(),
            state.nodes.len()
        ),
        k,
    ));
    if state.nodes.is_empty() {
        section = section.child(empty_line("ノードが登録されていません", k));
        return section;
    }
    section = section.child(table_header(
        &[
            ("ノード", 150.0),
            ("OS", 80.0),
            ("revision", 110.0),
            ("probe", 90.0),
            ("observer", 150.0),
            ("guard", 90.0),
            ("セッション", 90.0),
            ("epoch", 60.0),
            ("最終応答", 90.0),
        ],
        k,
    ));
    for node in &state.nodes {
        let selected = state.ops_node.as_deref() == Some(node.node_id.as_str());
        let node_id = node.node_id.clone();
        let probe = node
            .probe
            .as_ref()
            .map(|probe| {
                if !probe.ok {
                    ("失敗", k.c.danger.fg)
                } else if probe.guard_blocked == Some(true) {
                    ("合格", k.c.success.fg)
                } else {
                    ("要確認", k.c.warning.fg)
                }
            })
            .unwrap_or(("—", k.c.text_faint));
        let observer = node
            .config
            .as_ref()
            .map(|config| {
                let model = config
                    .observer_model
                    .as_deref()
                    .map(|model| truncate(model, 22))
                    .unwrap_or_else(|| "既定".to_owned());
                format!("{} · {model}", config.observer_mode)
            })
            .unwrap_or_else(|| "—".to_owned());
        let guard = node
            .config
            .as_ref()
            .map(|config| config.guard_mode.clone())
            .unwrap_or_else(|| "—".to_owned());
        section = section.child(
            row()
                .key(format!("ops-node-{}", node.node_id))
                .w_full()
                .h(size::ROW_CONTENT + 4.0)
                .px(space::SM)
                .gap(space::XS)
                .center_y()
                .radius(k.radius.xs)
                .fill(if selected { k.c.pressed } else { k.c.page })
                .hover_fill(k.c.hover)
                .on_press_tx(move |s: &mut AppState, tx| s.select_ops_node(node_id.clone(), tx))
                .child(
                    row()
                        .w(150.0)
                        .gap(space::SM)
                        .center_y()
                        .child(dot(if node.online {
                            k.c.success.fg
                        } else {
                            k.c.text_faint
                        }))
                        .child(
                            text(truncate(&node.node_id, 20))
                                .font(k.ty.small)
                                .color(k.c.text_base)
                                .truncate(),
                        ),
                )
                .child(cell(&node.host_os, 80.0, k, k.c.text_muted))
                .child(cell(
                    node.revision.as_deref().unwrap_or("—"),
                    110.0,
                    k,
                    k.c.text_muted,
                ))
                .child(
                    row()
                        .w(90.0)
                        .child(text(probe.0).font(k.ty.small).color(probe.1)),
                )
                .child(cell(&observer, 150.0, k, k.c.text_muted))
                .child(cell(&guard, 90.0, k, k.c.text_muted))
                .child(cell(
                    &node.sessions.len().to_string(),
                    90.0,
                    k,
                    k.c.text_muted,
                ))
                .child(cell(&node.epoch.to_string(), 60.0, k, k.c.text_faint))
                .child(cell(
                    &relative_time(&node.last_seen_at, state.now),
                    90.0,
                    k,
                    k.c.text_faint,
                )),
        );
    }
    section
}

fn probe_section(state: &AppState, k: &Kit) -> El {
    let Some(node) = state
        .ops_node
        .as_deref()
        .and_then(|node_id| state.node(node_id))
        .or_else(|| state.nodes.first())
    else {
        return col().w_full();
    };
    let mut section = col().w_full().gap(space::XS).child(section_title(
        "起動時 probe",
        &truncate(&node.node_id, 30),
        k,
    ));
    let Some(probe) = &node.probe else {
        return section.child(empty_line("このノードは probe を報告していません", k));
    };
    section = section
        .child(kv("結果", if probe.ok { "合格" } else { "失敗" }, k))
        .child(kv("確認時刻", &local_time(&probe.checked_at), k))
        .child(kv(
            "guard",
            match probe.guard_blocked {
                Some(true) => "ブロックを確認",
                Some(false) => "ブロックしない",
                None => "未確認",
            },
            k,
        ))
        .child(kv(
            "Memory",
            if probe.memory_available {
                "利用できる"
            } else {
                "利用できない"
            },
            k,
        ))
        .child(kv("ツール", &probe.tools.join(", "), k))
        .child(kv("フック", &probe.hooks.join(", "), k));
    if let Some(error) = &probe.error {
        section = section.child(text(error).font(k.ty.small).color(k.c.danger.fg).w_full());
    }
    section
}

fn cursor_section(state: &AppState, k: &Kit) -> El {
    let total = state.selected_data().map(|_| 0).unwrap_or(0);
    let _ = total;
    let cursor = state
        .meta_cursor_seq
        .map(|seq| format!("seq {seq}"))
        .unwrap_or_else(|| "—".to_owned());
    let runs = state.meta_runs.len();
    col()
        .w_full()
        .gap(space::XS)
        .child(section_title("カーソル", "meta/global", k))
        .child(kv("最後に処理した位置", &cursor, k))
        .child(kv("記録された実行", &format!("{runs} 件"), k))
        .child(kv("未処理", "meta 実行の to_seq より後のイベント", k))
        .child(kv(
            "直近のモデル",
            state
                .meta_runs
                .first()
                .and_then(|run| run.model.as_deref())
                .unwrap_or("—"),
            k,
        ))
}

fn meta_section(state: &AppState, k: &Kit) -> El {
    let mut section = col().w_full().gap(space::XS).child(section_title(
        "meta-runner",
        &format!("{} 件", state.meta_runs.len()),
        k,
    ));
    if let Some(error) = &state.meta_error {
        return section.child(text(error).font(k.ty.small).color(k.c.danger.fg).w_full());
    }
    if state.meta_runs.is_empty() {
        return section.child(empty_line("まだ実行記録がありません", k));
    }
    section = section.child(table_header(
        &[
            ("実行", 140.0),
            ("範囲", 110.0),
            ("所要", 60.0),
            ("patch", 60.0),
            ("harness", 110.0),
            ("検証", 100.0),
            ("結果", 110.0),
        ],
        k,
    ));
    for run in state.meta_runs.iter().take(20) {
        section = section.child(meta_row(run, k));
    }
    section
}

fn meta_row(run: &MetaRun, k: &Kit) -> El {
    let duration = crate::view::widgets::seconds_between(&run.started_at, &run.finished_at)
        .map(short_duration)
        .unwrap_or_else(|| "—".to_owned());
    let patches = format!(
        "{}",
        run.memory_put_ids.len() + run.memory_retired_ids.len()
    );
    let (ink, status) = if run.status == "ok" {
        (k.c.success.fg, "ok".to_owned())
    } else if run.status == "skipped" {
        (k.c.text_faint, "skip".to_owned())
    } else {
        (
            k.c.danger.fg,
            run.error
                .as_deref()
                .map(|error| format!("失敗 · {}", truncate(error, 40)))
                .unwrap_or_else(|| "失敗".to_owned()),
        )
    };
    // What the run ran: the branch and commit it reported, and the model when a
    // run used one. They are the difference between two runs of the same range.
    let harness = match (&run.branch, &run.commit) {
        (Some(branch), Some(commit)) => format!(
            "{}@{}",
            truncate(branch, 10),
            commit.chars().take(7).collect::<String>()
        ),
        (Some(branch), None) => truncate(branch, 12),
        _ => run.harness.clone(),
    };
    let range = format!("{} 件 {}→{}", run.event_count, run.from_seq, run.to_seq);
    row()
        .key(format!("meta-run-{}", run.run_id))
        .w_full()
        .h(size::ROW_CONTENT + 4.0)
        .px(space::SM)
        .gap(space::XS)
        .center_y()
        .radius(k.radius.xs)
        .child(cell(&truncate(&run.run_id, 18), 130.0, k, k.c.text_base))
        .child(cell(&range, 110.0, k, k.c.text_muted))
        .child(cell(&duration, 60.0, k, k.c.text_muted))
        .child(cell(&patches, 60.0, k, k.c.text_muted))
        .child(cell(&harness, 110.0, k, k.c.text_muted))
        .child(cell(
            &format!("{} / {}", run.test, run.shadow),
            100.0,
            k,
            k.c.text_muted,
        ))
        .child(
            row()
                .w(120.0)
                .child(text(status).font(k.ty.small).color(ink)),
        )
}

fn memory_section(state: &AppState, k: &Kit) -> El {
    let mut section = col().w_full().gap(space::XS).child(section_title(
        "Memory",
        &format!("{} スコープ", state.memory.len()),
        k,
    ));
    if let Some(error) = &state.memory_error {
        return section.child(text(error).font(k.ty.small).color(k.c.danger.fg).w_full());
    }
    if state.memory.is_empty() {
        return section.child(empty_line("Memory はまだ空です", k));
    }
    let units: u64 = state
        .memory
        .iter()
        .map(|scope| scope.units.len() as u64)
        .sum();
    let retired: u64 = state
        .memory
        .iter()
        .map(|scope| scope.tombstones.len() as u64)
        .sum();
    section = section
        .child(kv("ユニット", &units.to_string(), k))
        .child(kv("退役", &retired.to_string(), k))
        .child(table_header(
            &[
                ("スコープ", 230.0),
                ("ユニット", 80.0),
                ("退役", 60.0),
                ("revision", 70.0),
                ("patch", 90.0),
                ("更新", 110.0),
            ],
            k,
        ));
    for scope in &state.memory {
        section = section.child(memory_row(scope, k));
    }
    section
}

fn memory_row(scope: &MemoryScope, k: &Kit) -> El {
    row()
        .key(format!("memory-scope-{}", scope.scope))
        .w_full()
        .h(size::ROW_CONTENT + 4.0)
        .px(space::SM)
        .gap(space::XS)
        .center_y()
        .child(cell(&scope.scope, 230.0, k, k.c.text_base))
        .child(cell(
            &scope.units.len().to_string(),
            80.0,
            k,
            k.c.text_muted,
        ))
        .child(cell(
            &scope.tombstones.len().to_string(),
            60.0,
            k,
            k.c.text_muted,
        ))
        .child(cell(
            &format!("rev {}", scope.revision),
            70.0,
            k,
            k.c.text_faint,
        ))
        .child(cell(
            &format!("patch {}", scope.applied_patches),
            90.0,
            k,
            k.c.text_faint,
        ))
        .child(cell(
            &scope
                .updated_at
                .as_deref()
                .map(local_time)
                .unwrap_or_else(|| "—".to_owned()),
            110.0,
            k,
            k.c.text_faint,
        ))
}

fn memory_units(state: &AppState, k: &Kit) -> El {
    let mut section = col().w_full().gap(space::XS).child(section_title(
        "ユニット",
        "読み取り専用（Memory の編集はここではしない）",
        k,
    ));
    for scope in &state.memory {
        for unit in scope.units.iter().take(40) {
            section = section.child(
                row()
                    .key(format!("memory-unit-{}", unit.id))
                    .w_full()
                    .min_h(size::ROW_CONTENT)
                    .px(space::SM)
                    .gap(space::SM)
                    .center_y()
                    .child(
                        text(truncate(&unit.id, 34))
                            .font(k.ty.mono)
                            .color(k.c.text_base)
                            .w(240.0)
                            .truncate(),
                    )
                    .child(
                        text(truncate(&unit.content, 90))
                            .font(k.ty.small)
                            .color(k.c.text_muted)
                            .grow(1.0)
                            .truncate(),
                    )
                    .child(
                        text(format!("根拠 {}", unit.evidence_count))
                            .font(k.ty.small)
                            .color(k.c.text_faint),
                    )
                    .child(
                        text(if unit.superseded_by.is_some() {
                            "退役".to_owned()
                        } else {
                            local_time(&unit.unit_time)
                        })
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                    ),
            );
        }
        for tombstone in scope.tombstones.iter().take(20) {
            section = section.child(
                row()
                    .key(format!("memory-tombstone-{}", tombstone.id))
                    .w_full()
                    .min_h(size::ROW_CONTENT)
                    .px(space::SM)
                    .gap(space::SM)
                    .center_y()
                    .child(
                        text(truncate(&tombstone.id, 34))
                            .font(k.ty.mono)
                            .color(k.c.text_faint)
                            .w(240.0)
                            .truncate(),
                    )
                    .child(
                        text(truncate(&tombstone.reason, 80))
                            .font(k.ty.small)
                            .color(k.c.text_faint)
                            .grow(1.0)
                            .truncate(),
                    )
                    .child(
                        text(local_time(&tombstone.retired_at))
                            .font(k.ty.small)
                            .color(k.c.text_faint),
                    ),
            );
        }
    }
    if state.memory.iter().all(|scope| scope.units.is_empty()) {
        section = section.child(empty_line("ユニットはありません", k));
    }
    section
}

fn writers_section(state: &AppState, k: &Kit) -> El {
    let mut section = col().w_full().gap(space::XS).child(section_title(
        "実行中のセッション",
        "writer ロックと世代",
        k,
    ));
    let mut any = false;
    for session in &state.sessions {
        let Some(data) = state.data.get(&session.session_id) else {
            continue;
        };
        if !(data.running || data.summary.status == "active") {
            continue;
        }
        any = true;
        let ownership = data.ownership.as_ref();
        let generation = ownership
            .map(|ownership| ownership.generation.to_string())
            .unwrap_or_else(|| "—".to_owned());
        let writer = ownership
            .and_then(|ownership| ownership.writer.as_ref())
            .map(|writer| {
                format!(
                    "{} が書き込み中（{}）",
                    truncate(&writer.client_id, 16),
                    local_time(&writer.acquired_at)
                )
            })
            .unwrap_or_else(|| "書き込みなし".to_owned());
        // Which node may write it, and whether that node is still there: an
        // active session owned by an offline node is a stuck session.
        let owner = ownership
            .map(|ownership| {
                format!(
                    "{} · {} · gen {}",
                    truncate(&ownership.node_id, 16),
                    if ownership.node_online {
                        "online"
                    } else {
                        "offline"
                    },
                    ownership.generation
                )
            })
            .unwrap_or_else(|| format!("gen {generation}"));
        let _ = &generation;
        section = section.child(
            row()
                .key(format!("writer-{}", session.session_id))
                .w_full()
                .h(size::ROW_CONTENT + 4.0)
                .px(space::SM)
                .gap(space::SM)
                .center_y()
                .child(
                    text(truncate(&state.session_title(session), 34))
                        .font(k.ty.small)
                        .color(k.c.text_base)
                        .grow(1.0)
                        .truncate(),
                )
                .child(text(owner).font(k.ty.mono).color(k.c.text_muted))
                .child(text(writer).font(k.ty.small).color(k.c.text_faint)),
        );
    }
    if !any {
        section = section.child(empty_line("実行中のセッションはありません", k));
    }
    section
}

fn inspector(state: &AppState, node_id: Option<&str>, k: &Kit) -> El {
    let node = node_id.and_then(|node_id| state.node(node_id));
    let mut body = col().w_full().gap(space::XS).padding(space::MD);
    let Some(node) = node else {
        body = body.child(empty_line("ノードを選んでください", k));
        return inspector_frame(body, k);
    };
    body = body
        .child(
            row()
                .w_full()
                .gap(space::SM)
                .center_y()
                .child(dot(if node.online {
                    k.c.success.fg
                } else {
                    k.c.text_faint
                }))
                .child(
                    text(&node.node_id)
                        .font(k.ty.ui_medium)
                        .color(k.c.text_base),
                ),
        )
        .child(kv("OS", &node.host_os, k))
        .child(kv(
            "状態",
            if node.online {
                "オンライン"
            } else {
                "オフライン"
            },
            k,
        ))
        .child(kv_mono("epoch", &node.epoch.to_string(), k))
        .child(kv("登録", &local_time(&node.registered_at), k))
        .child(kv(
            "最終応答",
            &relative_time(&node.last_seen_at, state.now),
            k,
        ))
        .child(kv(
            "harness revision",
            node.revision.as_deref().unwrap_or("—"),
            k,
        ))
        .child(kv(
            "プロジェクト",
            &format!("{} 件", node.projects.len()),
            k,
        ))
        .child(kv("セッション", &format!("{} 件", node.sessions.len()), k));
    if let Some(config) = &node.config {
        body = body
            .child(pane_title("設定", k))
            .child(kv("observer", &config.observer_mode, k))
            .child(kv(
                "observer model",
                config.observer_model.as_deref().unwrap_or("既定"),
                k,
            ))
            .child(kv("guard", &config.guard_mode, k))
            .child(kv(
                "guard allow",
                &format!("{} 件", config.guard_allow.len()),
                k,
            ))
            .child(kv(
                "blob 退避",
                &format!("{} KiB", config.blob_threshold_bytes / 1024),
                k,
            ));
    }
    if state.mode.desktop() {
        body = body
            .child(pane_title("ローカル pi-node", k))
            .child(kv("状態", &state.local_node_status.summary(), k))
            .child(
                rune_kit::Button::new("ローカル pi-node を再起動")
                    .variant(rune_kit::ButtonVariant::Outline)
                    .on_press(|s: &mut AppState| s.restart_local_node())
                    .build(k),
            );
    }
    inspector_frame(body, k)
}

fn inspector_frame(body: El, k: &Kit) -> El {
    col()
        .key("ops-inspector")
        .w(measure::DETAIL_DEFAULT)
        .h_full()
        .min_h(0.0)
        .border(size::HAIRLINE, k.c.border_base)
        .fill(k.c.bg_base)
        .scroll(ScrollSpec::default())
        .child(body)
}

fn section_title(title: &str, meta: &str, k: &Kit) -> El {
    row()
        .w_full()
        .gap(space::SM)
        .center_y()
        .child(text(title).font(k.ty.small_medium).color(k.c.text_base))
        .child(
            text(meta)
                .font(k.ty.small)
                .color(k.c.text_faint)
                .grow(1.0)
                .truncate(),
        )
}

fn table_header(columns: &[(&str, f32)], k: &Kit) -> El {
    let mut row_ = row().w_full().px(space::SM).gap(space::XS).pb(space::XS);
    for (title, width) in columns {
        row_ = row_.child(
            text(*title)
                .font(k.ty.small)
                .color(k.c.text_faint)
                .w(*width)
                .truncate(),
        );
    }
    row_
}

fn cell(value: &str, width: f32, k: &Kit, ink: rune::Color) -> El {
    text(value).font(k.ty.small).color(ink).w(width).truncate()
}

fn empty_line(message: &str, k: &Kit) -> El {
    text(message)
        .font(k.ty.small)
        .color(k.c.text_faint)
        .py(space::SM)
}
