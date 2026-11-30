//! The ops screen, as the design draws it: a title, four tabs, and a scrolling
//! column of tables with an inspector beside it.
//!
//! This screen is global, not project-scoped: node epochs and harness revisions,
//! the writer lock of running sessions, the Memory each scope holds, and what
//! the meta runner did and where its cursor stands. Everything here is read —
//! no button changes a node, a Memory unit or a run.

use rune::{El, ScrollSpec, col, row, spacer, text};
use rune_kit::{Button, ButtonVariant, Kit};

use crate::app::{AppState, OpsSelection, OpsTab};
use crate::model::{MemoryScope, MetaCursor, MetaRun, NodeSummary, truncate};
use crate::tokens::{color, measure, radius, size, space};
use crate::view::icons;
use crate::view::widgets::{
    Tone, badge, dot, kv, kv_el, quote, relative_time, short_duration, stamp,
};

pub fn body(state: &AppState, k: &Kit) -> El {
    col()
        .key("ops")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .child(header(state, k))
        .child(tabs(state, k))
        .child(
            row()
                .w_full()
                .grow(1.0)
                .min_h(0.0)
                .child(column(state, k))
                .child(inspector(state, k)),
        )
}

fn header(state: &AppState, k: &Kit) -> El {
    let hub = state
        .endpoints
        .as_ref()
        .map(|endpoints| endpoints.http_base.clone())
        .unwrap_or_else(|| "no hub".to_owned());
    let host = hub
        .trim_start_matches("http://")
        .trim_start_matches("https://")
        .trim_end_matches('/')
        .to_owned();
    row()
        .key("ops-head")
        .w_full()
        .h(size::HEAD)
        .px(space::S5)
        .gap(space::S4)
        .center_y()
        .child(text("運用").font(k.ty.body_medium).color(k.c.text_base))
        .child(
            text(format!(
                "Hub {host} · {}",
                crate::view::connection_text(state)
            ))
            .font(k.ty.small)
            .color(k.c.text_muted),
        )
}

fn tabs(state: &AppState, k: &Kit) -> El {
    let mut line = row()
        .key("ops-tabs")
        .w_full()
        .h(size::TABS)
        .px(space::S5)
        .gap(space::S5)
        .center_y()
        .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k.c.border_base);
    for tab in [
        OpsTab::Overview,
        OpsTab::Nodes,
        OpsTab::Meta,
        OpsTab::Memory,
    ]
    .into_iter()
    {
        let label = match tab {
            OpsTab::Overview => "概要",
            OpsTab::Nodes => "ノード",
            OpsTab::Meta => "meta",
            OpsTab::Memory => "Memory",
        };
        let on = state.ops_tab == tab;
        line = line.child(
            col()
                .key(format!("ops-tab:{label}"))
                .pb(space::S2)
                .gap(0.0)
                .border_sides([0.0, 0.0, if on { 2.0 } else { 0.0 }, 0.0], k.c.text_accent)
                .on_press_tx(move |s: &mut AppState, tx| s.set_ops_tab(tab, tx))
                .child(text(label).font(k.ty.small).color(if on {
                    k.c.text_base
                } else {
                    k.c.text_muted
                })),
        );
    }
    line
}

fn column(state: &AppState, k: &Kit) -> El {
    let mut body = col().w_full().grow(1.0).pb(space::S5).gap(0.0);
    if let Some(alert) = observer_alert(state, k) {
        body = body.child(alert);
    }
    body = match state.ops_tab {
        OpsTab::Overview => body
            .child(nodes_section(state, k))
            .child(meta_section(state, k))
            .child(memory_table(state, k)),
        OpsTab::Nodes => body
            .child(nodes_section(state, k))
            .child(probe_section(state, k)),
        OpsTab::Meta => body
            .child(cursor_section(state, k))
            .child(meta_section(state, k)),
        OpsTab::Memory => body
            .child(memory_table(state, k))
            .child(memory_units_table(state, k)),
    };
    col()
        .key("ops-column")
        .grow(1.0)
        .min_h(0.0)
        .scroll(ScrollSpec::default())
        .child(body)
}

/// A judge that fails for several sessions at once is one problem, not many: it
/// is said once, with the reason and a way to the sessions it affects.
fn observer_alert(state: &AppState, k: &Kit) -> Option<El> {
    let mut failing: Vec<&crate::model::SessionSummary> = Vec::new();
    let mut reason = String::new();
    let mut node = String::new();
    for session in &state.sessions {
        let Some(data) = state.data.get(&session.session_id) else {
            continue;
        };
        let stats = data.stats();
        if stats.observer_failures > 0 {
            failing.push(session);
            if reason.is_empty() {
                reason = data
                    .items
                    .iter()
                    .find_map(|item| match &item.kind {
                        crate::model::ItemKind::Proxy { info } => info.error.clone(),
                        _ => None,
                    })
                    .unwrap_or_default();
            }
            if node.is_empty() {
                node = session.node_id.clone();
            }
        }
    }
    if failing.is_empty() {
        return None;
    }
    let first = failing[0].session_id.clone();
    Some(
        row()
            .key("ops-alert")
            .w_full()
            .h(size::HEAD - 14.0)
            .mx(space::S5)
            .mt(space::S4)
            .px(space::S4)
            .gap(space::S3)
            .center_y()
            .radius(radius::R1)
            .fill(k.c.warning.bg)
            .border(size::HAIRLINE, k.c.warning.border)
            .child(badge("observer", Tone::Warn, k))
            .child(
                text(format!(
                    "{} の判定が {} セッションで失敗",
                    truncate(&node, 16),
                    failing.len()
                ))
                .font(k.ty.small)
                .color(k.c.warning.fg),
            )
            .child(
                text(reason)
                    .font(k.ty.mono)
                    .color(k.c.text_faint)
                    .grow(1.0)
                    .truncate(),
            )
            .child(
                row()
                    .gap(space::S2)
                    .center_y()
                    .on_press_tx(move |s: &mut AppState, tx| {
                        s.jump_to_trajectory(first.clone(), tx)
                    })
                    .child(
                        text("該当セッションの軌跡")
                            .font(k.ty.small)
                            .color(k.c.text_accent),
                    )
                    .child(rune::icon(&icons::ARROW_RIGHT, 11.0).color(k.c.text_accent)),
            ),
    )
}

fn section_head(title: &str, right: Vec<El>, k: &Kit) -> El {
    let mut line = row()
        .key(format!("ops-section:{title}"))
        .w_full()
        .h(size::SEC + 4.0)
        .mx(space::S5)
        .mt(space::S4)
        .gap(space::S3)
        .center_y()
        .child(text(title).font(k.ty.small_medium).color(k.c.text_base))
        .child(spacer());
    for item in right {
        line = line.child(item);
    }
    line
}

fn muted(value: String, k: &Kit) -> El {
    text(value).font(k.ty.small).color(k.c.text_faint)
}

fn nodes_section(state: &AppState, k: &Kit) -> El {
    let online = state.nodes.iter().filter(|node| node.online).count();
    let mut section = col().w_full().child(section_head(
        "ノード",
        vec![muted(
            format!("オンライン {online} / {}", state.nodes.len()),
            k,
        )],
        k,
    ));
    section = section.child(row_header(
        &[
            ("", 14.0),
            ("ノード", 84.0),
            ("OS", 58.0),
            ("revision", 80.0),
            ("probe", 58.0),
            ("observer", 132.0),
            ("guard", 88.0),
            ("実行中", 44.0),
            ("応答", 48.0),
            ("epoch", 34.0),
        ],
        k,
    ));
    if state.nodes.is_empty() {
        return section.child(empty_row("ノードが登録されていません", 12, k));
    }
    for node in &state.nodes {
        section = section.child(node_row(state, node, k));
    }
    section
}

fn node_row(state: &AppState, node: &NodeSummary, k: &Kit) -> El {
    let selected = matches!(
        &state.ops_selected,
        Some(OpsSelection::Node(id)) if id == &node.node_id
    );
    let id = node.node_id.clone();
    let probe = node.probe.as_ref();
    let config = node.config.as_ref();
    let observer_failed = node
        .sessions
        .iter()
        .filter(|session_id| {
            state
                .data
                .get(*session_id)
                .map(|data| data.stats().observer_failures > 0)
                .unwrap_or(false)
        })
        .count();
    let mut observer_cell = row().w(132.0).gap(space::S2).center_y();
    if let Some(config) = config {
        observer_cell = observer_cell.child(muted(config.observer_mode.clone(), k));
        if observer_failed > 0 {
            observer_cell = observer_cell.child(badge("失敗率 100%", Tone::Warn, k));
        }
    }
    let guard = config
        .map(|config| {
            format!(
                "{} · block {}",
                config.guard_mode,
                state_guard_blocks(state, node)
            )
        })
        .unwrap_or_else(|| "—".to_owned());
    table_row(
        vec![
            row().w(14.0).center().child(dot(if node.online {
                k.c.success.fg
            } else {
                k.c.text_faint
            })),
            cell(truncate(&node.node_id, 12), 84.0, k.c.text_base, k),
            cell(truncate(&node.host_os, 8), 58.0, k.c.text_muted, k),
            mono_cell(
                node.revision.as_deref().unwrap_or("—"),
                110.0,
                k.c.text_muted,
                k,
            ),
            row().w(58.0).center_y().child(match probe {
                Some(probe) if probe.ok => badge("合格", Tone::Ok, k),
                Some(_) => badge("失敗", Tone::Error, k),
                None => muted("—".to_owned(), k),
            }),
            observer_cell,
            cell(guard, 88.0, k.c.text_muted, k),
            cell(
                state_running_sessions(state, node).to_string(),
                44.0,
                k.c.text_muted,
                k,
            ),
            cell(
                relative_time(&node.last_seen_at, state.now),
                80.0,
                k.c.text_faint,
                k,
            ),
            cell(node.epoch.to_string(), 34.0, k.c.text_faint, k),
        ],
        selected,
        move |s: &mut AppState, tx| s.select_ops_node(id.clone(), tx),
    )
}

fn state_running_sessions(state: &AppState, node: &NodeSummary) -> u64 {
    node.sessions
        .iter()
        .filter(|session_id| {
            state
                .data
                .get(*session_id)
                .map(|data| data.running || data.summary.status == "active")
                .unwrap_or(false)
        })
        .count() as u64
}

fn state_guard_blocks(state: &AppState, node: &NodeSummary) -> u64 {
    node.sessions
        .iter()
        .filter_map(|session_id| state.data.get(session_id))
        .map(|data| data.stats().guard_blocks)
        .sum()
}

fn probe_section(state: &AppState, k: &Kit) -> El {
    let node = state
        .nodes
        .iter()
        .find(|node| matches!(&state.ops_selected, Some(OpsSelection::Node(id)) if id == &node.node_id))
        .or_else(|| state.nodes.first());
    let Some(node) = node else {
        return col().w_full();
    };
    let section = col().w_full().child(section_head(
        "起動時 probe",
        vec![muted(truncate(&node.node_id, 24), k)],
        k,
    ));
    let Some(probe) = &node.probe else {
        return section.child(empty_row("このノードは probe を報告していません", 12, k));
    };
    let mut rows = col().w_full().px(space::S5).gap(space::S1);
    rows = rows
        .child(kv(
            "結果",
            if probe.ok { "合格" } else { "失敗" },
            measure::KV_KEY_OPS,
            false,
            k,
        ))
        .child(kv(
            "確認",
            &stamp(&probe.checked_at),
            measure::KV_KEY_OPS,
            true,
            k,
        ))
        .child(kv(
            "guard",
            match probe.guard_blocked {
                Some(true) => "ブロックを確認",
                Some(false) => "ブロックしない",
                None => "未確認",
            },
            measure::KV_KEY_OPS,
            false,
            k,
        ))
        .child(kv(
            "Memory",
            if probe.memory_available {
                "利用できる"
            } else {
                "利用できない"
            },
            measure::KV_KEY_OPS,
            false,
            k,
        ))
        .child(kv(
            "ツール",
            &format!("{} / {}", probe.tools.len(), probe.tools.join(", ")),
            measure::KV_KEY_OPS,
            false,
            k,
        ))
        .child(kv(
            "フック",
            &format!("{} / {}", probe.hooks.len(), probe.hooks.join(", ")),
            measure::KV_KEY_OPS,
            false,
            k,
        ));
    if let Some(error) = &probe.error {
        rows = rows.child(text(error).font(k.ty.small).color(k.c.danger.fg).w_full());
    }
    section.child(rows)
}

fn cursor_section(state: &AppState, k: &Kit) -> El {
    let cursor = cursor_text(&state.meta_cursor);
    let unprocessed = state
        .meta_runs
        .first()
        .map(|run| run.event_count)
        .unwrap_or(0);
    let mut rows = col().w_full().px(space::S5).gap(space::S1);
    rows = rows
        .child(kv("カーソル", "meta/global", measure::KV_KEY_OPS, true, k))
        .child(kv("位置", &cursor, measure::KV_KEY_OPS, true, k));
    if let MetaCursor::Failed(error) = &state.meta_cursor {
        rows = rows.child(text(error).font(k.ty.small).color(k.c.danger.fg).w_full());
    }
    rows = rows
        .child(kv(
            "記録された実行",
            &format!("{} 件", state.meta_runs.len()),
            measure::KV_KEY_OPS,
            false,
            k,
        ))
        .child(kv(
            "直近の範囲",
            &format!("{unprocessed} 件"),
            measure::KV_KEY_OPS,
            false,
            k,
        ));
    col()
        .w_full()
        .child(section_head("カーソル", Vec::new(), k))
        .child(rows)
}

fn cursor_text(cursor: &MetaCursor) -> String {
    match cursor {
        MetaCursor::Unknown => "—".to_owned(),
        MetaCursor::NotCreated => "未作成".to_owned(),
        MetaCursor::At(seq) => format!("seq {seq}"),
        MetaCursor::Failed(_) => "読めません".to_owned(),
    }
}

fn meta_section(state: &AppState, k: &Kit) -> El {
    let mut section = col().w_full().child(section_head(
        "meta-runner",
        vec![
            muted("meta/global".to_owned(), k),
            muted(cursor_text(&state.meta_cursor), k),
        ],
        k,
    ));
    if let Some(error) = &state.meta_error {
        return section.child(empty_row(error, 12, k));
    }
    section = section.child(row_header(
        &[
            ("実行", 118.0),
            ("範囲", 92.0),
            ("開始", 40.0),
            ("所要", 52.0),
            ("patch", 66.0),
            ("harness", 96.0),
            ("テスト", 40.0),
            ("Shadow", 48.0),
            ("結果", 76.0),
        ],
        k,
    ));
    if state.meta_runs.is_empty() {
        return section.child(empty_row("まだ実行記録がありません", 12, k));
    }
    for run in state.meta_runs.iter().take(20) {
        section = section.child(meta_row(state, run, k));
    }
    section
}

fn meta_row(state: &AppState, run: &MetaRun, k: &Kit) -> El {
    let selected = matches!(
        &state.ops_selected,
        Some(OpsSelection::MetaRun(id)) if id == &run.run_id
    );
    let id = run.run_id.clone();
    let duration = crate::view::widgets::seconds_between(&run.started_at, &run.finished_at)
        .map(short_duration)
        .unwrap_or_else(|| "—".to_owned());
    let patches = format!(
        "{} +{}",
        if run.memory_put_ids.is_empty() {
            "—".to_owned()
        } else {
            run.memory_put_ids.len().to_string()
        },
        run.memory_retired_ids.len()
    );
    let status_badge = if run.status == "ok" {
        badge("ok", Tone::Ok, k)
    } else if run.status == "skipped" {
        badge("skip", Tone::Plain, k)
    } else {
        badge(
            &run.error
                .as_deref()
                .map(|error| format!("中断 · {}", truncate(error, 14)))
                .unwrap_or_else(|| "中断".to_owned()),
            Tone::Error,
            k,
        )
    };
    let harness = match (&run.branch, &run.commit) {
        (Some(branch), _) => branch.clone(),
        _ => run.harness.clone(),
    };
    table_row(
        vec![
            mono_cell(&truncate(&run.run_id, 14), 118.0, k.c.text_base, k),
            cell(
                format!("{} 件 {}→{}", run.event_count, run.from_seq, run.to_seq),
                120.0,
                k.c.text_faint,
                k,
            ),
            cell(
                crate::view::widgets::local_time(&run.started_at),
                40.0,
                k.c.text_faint,
                k,
            ),
            cell(duration, 52.0, k.c.text_base, k),
            cell(patches, 66.0, k.c.text_muted, k),
            cell(truncate(&harness, 12), 96.0, k.c.text_muted, k),
            row()
                .w(40.0)
                .center_y()
                .child(muted(truncate(&run.test, 4), k)),
            cell(truncate(&run.shadow, 6), 48.0, k.c.text_muted, k),
            row().w(76.0).center_y().child(status_badge),
        ],
        selected,
        move |s: &mut AppState, tx| s.select_ops_run(id.clone(), tx),
    )
}

fn memory_table(state: &AppState, k: &Kit) -> El {
    let units: usize = state.memory.iter().map(|scope| scope.units.len()).sum();
    let replaced = state
        .memory
        .iter()
        .flat_map(|scope| scope.units.iter())
        .filter(|unit| unit.superseded_by.is_some())
        .count();
    let retired: usize = state
        .memory
        .iter()
        .map(|scope| scope.tombstones.len())
        .sum();
    let updated = state
        .memory
        .iter()
        .filter_map(|scope| scope.updated_at.clone())
        .max();
    let globals = state
        .memory
        .iter()
        .filter(|scope| scope.scope == "global")
        .map(|scope| scope.units.len())
        .sum::<usize>();
    let projects = units - globals;
    let mut section = col().w_full().child(section_head(
        "Memory",
        vec![
            muted(
                format!(
                    "global {globals} · project {projects} · 置換済み {replaced} · 廃止 {retired}"
                ),
                k,
            ),
            muted(
                updated
                    .map(|ts| format!("最終更新 {}", crate::view::widgets::local_time(&ts)))
                    .unwrap_or_default(),
                k,
            ),
        ],
        k,
    ));
    if let Some(error) = &state.memory_error {
        return section.child(empty_row(error, 12, k));
    }
    section = section.child(row_header(
        &[
            ("スコープ", 76.0),
            ("ユニット", 188.0),
            ("内容", 236.0),
            ("根拠", 34.0),
            ("更新", 46.0),
        ],
        k,
    ));
    if state.memory.is_empty() {
        return section.child(empty_row("Memory はまだ空です", 12, k));
    }
    let mut shown = 0;
    for scope in &state.memory {
        for unit in scope.units.iter().take(4) {
            shown += 1;
            section = section.child(
                row()
                    .key(format!("memory-unit-{}", unit.id))
                    .w_full()
                    .h(size::ROW)
                    .mx(space::S5)
                    .gap(space::S3)
                    .center_y()
                    .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k.c.border_base)
                    .child(cell(truncate(&scope.scope, 10), 76.0, k.c.text_faint, k))
                    .child(mono_cell(&truncate(&unit.id, 26), 188.0, k.c.text_muted, k))
                    .child(cell(
                        truncate(&unit.content.replace('\n', " "), 60),
                        360.0,
                        k.c.text_base,
                        k,
                    ))
                    .child(cell(
                        unit.evidence_count.to_string(),
                        34.0,
                        k.c.text_muted,
                        k,
                    ))
                    .child(cell(
                        crate::view::widgets::local_time(&unit.unit_time),
                        70.0,
                        k.c.text_faint,
                        k,
                    )),
            );
        }
    }
    if units > shown {
        section = section.child(empty_row(
            &format!("ほか {} ユニット · Memory タブで絞り込み", units - shown),
            12,
            k,
        ));
    }
    section
}

fn memory_units_table(state: &AppState, k: &Kit) -> El {
    let mut section = col().w_full().child(section_head(
        "ユニット",
        vec![muted("読み取り専用（編集はここではしない）".to_owned(), k)],
        k,
    ));
    for scope in &state.memory {
        section = section.child(scope_units(scope, k));
    }
    if state.memory.iter().all(|scope| scope.units.is_empty()) {
        section = section.child(empty_row("ユニットはありません", 12, k));
    }
    section
}

fn scope_units(scope: &MemoryScope, k: &Kit) -> El {
    let mut rows = col().w_full().child(
        row()
            .w_full()
            .mx(space::S5)
            .px(space::S3)
            .h(size::FOLD)
            .gap(space::S3)
            .center_y()
            .child(
                text(truncate(&scope.scope, 30))
                    .font(k.ty.small_medium)
                    .color(k.c.text_base),
            )
            .child(muted(format!("rev {}", scope.revision), k))
            .child(muted(format!("patch {}", scope.applied_patches), k)),
    );
    for unit in &scope.units {
        rows = rows
            .child(
                row()
                    .key(format!("memory-unit-full-{}", unit.id))
                    .w_full()
                    .min_h(size::ROW)
                    .mx(space::S5)
                    .px(space::S3)
                    .gap(space::S3)
                    .center_y()
                    .child(mono_cell(&truncate(&unit.id, 34), 260.0, k.c.text_base, k))
                    .child(
                        text(truncate(&unit.content, 90))
                            .font(k.ty.small)
                            .color(k.c.text_muted)
                            .grow(1.0)
                            .truncate(),
                    )
                    .child(muted(format!("根拠 {}", unit.evidence_count), k))
                    .child(muted(
                        if unit.superseded_by.is_some() {
                            "退役".to_owned()
                        } else {
                            crate::view::widgets::local_time(&unit.unit_time)
                        },
                        k,
                    )),
            )
            .child(
                col()
                    .w_full()
                    .mx(space::S5)
                    .px(space::S3)
                    .pb(space::S2)
                    .child(
                        text(truncate(&unit.content, 200))
                            .font(k.ty.small)
                            .color(k.c.text_faint)
                            .w_full(),
                    ),
            );
    }
    for tombstone in &scope.tombstones {
        rows = rows.child(
            row()
                .key(format!("memory-tombstone-{}", tombstone.id))
                .w_full()
                .h(size::ROW)
                .mx(space::S5)
                .px(space::S3)
                .gap(space::S3)
                .center_y()
                .child(mono_cell(
                    &truncate(&tombstone.id, 34),
                    260.0,
                    k.c.text_faint,
                    k,
                ))
                .child(
                    text(truncate(&tombstone.reason, 60))
                        .font(k.ty.small)
                        .color(k.c.text_faint)
                        .grow(1.0),
                )
                .child(muted(
                    crate::view::widgets::local_time(&tombstone.retired_at),
                    k,
                )),
        );
    }
    rows
}

fn empty_row(message: &str, pad: i32, k: &Kit) -> El {
    let _ = k;
    row()
        .w_full()
        .h(size::ROW)
        .mx(space::S5)
        .px(space::S3)
        .pl(pad as f32)
        .child(text(message).font(k.ty.small).color(k.c.text_faint))
}

fn row_header(columns: &[(&str, f32)], k: &Kit) -> El {
    let mut line = row()
        .w_full()
        .h(size::FOLD)
        .mx(space::S5)
        .px(space::S3)
        .gap(space::S3)
        .center_y()
        .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k.c.border_base);
    for (title, width) in columns {
        line = line.child(
            text(*title)
                .font(k.ty.small)
                .color(k.c.text_faint)
                .w(*width),
        );
    }
    line
}

fn table_row(
    cells: Vec<El>,
    selected: bool,
    on_press: impl Fn(&mut AppState, &mut rune::Tx) + 'static,
) -> El {
    let mut line = row()
        .w_full()
        .h(size::ROW)
        .mx(space::S5)
        .px(space::S3)
        .gap(space::S3)
        .center_y()
        .fill(if selected { k_selected() } else { k_none() })
        .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k_line())
        .on_press_tx(on_press);
    for cell_el in cells {
        line = line.child(cell_el);
    }
    line
}

fn k_selected() -> rune::Color {
    rune::color::hex("#222a38").expect("selected row")
}

fn k_none() -> rune::Color {
    rune::oklch(0.0, 0.0, 0.0).alpha(0.0)
}

fn k_line() -> rune::Color {
    rune::color::hex("#222222").expect("row line")
}

fn cell(value: impl Into<String>, width: f32, ink: rune::Color, k: &Kit) -> El {
    text(value.into())
        .font(k.ty.small)
        .color(ink)
        .w(width)
        .truncate()
}

fn mono_cell(value: &str, width: f32, ink: rune::Color, k: &Kit) -> El {
    text(value).font(k.ty.mono).color(ink).w(width).truncate()
}

fn inspector(state: &AppState, k: &Kit) -> El {
    let mut body = col().w_full().gap(space::S1).padding(space::S4);
    match &state.ops_selected {
        Some(OpsSelection::MetaRun(run_id)) => {
            let run = state.meta_runs.iter().find(|run| &run.run_id == run_id);
            body = match run {
                Some(run) => meta_detail(run, k),
                None => body.child(
                    text("この実行記録はまだ読み込まれていません")
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                ),
            };
        }
        Some(OpsSelection::Node(_)) | None => body = node_detail(state, k),
    }
    col()
        .key("ops-detail")
        .w(measure::OPS_DETAIL)
        .min_h(0.0)
        .padding(space::S4)
        .border_sides([0.0, 0.0, 0.0, size::HAIRLINE], k.c.border_base)
        .fill(k.c.bg_base)
        .scroll(ScrollSpec::default())
        .child(body)
}

fn detail_head(title: &str, tint: Option<rune::Color>, k: &Kit) -> El {
    let mut line = row()
        .w_full()
        .mt(space::S4)
        .mb(space::S3)
        .gap(space::S3)
        .center_y();
    if let Some(tint) = tint {
        line = line.child(dot(tint));
    }
    line.child(text(title).font(k.ty.small_medium).color(k.c.text_base))
}

fn node_detail(state: &AppState, k: &Kit) -> El {
    let node = state
        .nodes
        .iter()
        .find(|node| matches!(&state.ops_selected, Some(OpsSelection::Node(id)) if id == &node.node_id))
        .or_else(|| state.nodes.first());
    let Some(node) = node else {
        return col().child(
            text("ノードが登録されていません")
                .font(k.ty.small)
                .color(k.c.text_faint),
        );
    };
    let mut body = col().w_full().gap(space::S1).child(detail_head(
        &node.node_id,
        Some(if node.online {
            k.c.success.fg
        } else {
            k.c.text_faint
        }),
        k,
    ));
    body = body
        .child(kv("OS", &node.host_os, measure::KV_KEY_OPS, false, k))
        .child(kv(
            "接続",
            &format!("{} から · epoch {}", stamp(&node.registered_at), node.epoch),
            measure::KV_KEY_OPS,
            false,
            k,
        ))
        .child(kv(
            "最終応答",
            &relative_time(&node.last_seen_at, state.now),
            measure::KV_KEY_OPS,
            false,
            k,
        ));
    for project in &node.projects {
        body = body.child(kv_el(
            if project.project_id.is_empty() {
                "プロジェクト"
            } else {
                &project.project_id
            },
            text(project.local_path.clone().unwrap_or_else(|| "—".to_owned()))
                .font(k.ty.small)
                .color(k.c.text_faint),
            measure::KV_KEY_OPS,
            k,
        ));
    }
    body = body.child(detail_head("harness revision", None, k));
    body = body.child(kv(
        "active",
        node.revision.as_deref().unwrap_or("—"),
        measure::KV_KEY_OPS,
        true,
        k,
    ));
    if let Some(probe) = &node.probe {
        body = body.child(kv(
            "起動時 probe",
            &format!(
                "{} · tools {}/{} · hooks {}/{} · {}",
                if probe.ok { "合格" } else { "失敗" },
                probe.tools.len(),
                probe.tools.len(),
                probe.hooks.len(),
                probe.hooks.len(),
                stamp(&probe.checked_at)
            ),
            measure::KV_KEY_OPS,
            false,
            k,
        ));
    }
    if let Some(config) = &node.config {
        body = body.child(detail_head("設定", None, k));
        body = body
            .child(kv_el(
                "observer",
                row()
                    .gap(space::S2)
                    .child(muted(config.observer_mode.clone(), k))
                    .child(
                        text(
                            config
                                .observer_model
                                .clone()
                                .unwrap_or_else(|| "既定".to_owned()),
                        )
                        .font(k.ty.mono)
                        .color(k.c.text_faint),
                    ),
                measure::KV_KEY_OPS,
                k,
            ))
            .child(kv(
                "guard",
                &format!(
                    "{} · 許可 {}",
                    config.guard_mode,
                    if config.guard_allow.is_empty() {
                        "なし".to_owned()
                    } else {
                        format!("{} 件", config.guard_allow.len())
                    }
                ),
                measure::KV_KEY_OPS,
                false,
                k,
            ))
            .child(kv(
                "blob 退避",
                &format!("{} KiB 超", config.blob_threshold_bytes / 1024),
                measure::KV_KEY_OPS,
                false,
                k,
            ));
    }
    let running: Vec<&crate::model::SessionSummary> = state
        .sessions
        .iter()
        .filter(|session| {
            state
                .data
                .get(&session.session_id)
                .map(|data| data.running || data.summary.status == "active")
                .unwrap_or(false)
        })
        .collect();
    body = body.child(detail_head("実行中のセッション", None, k));
    if running.is_empty() {
        body = body.child(muted("実行中のセッションはありません".to_owned(), k));
    }
    for session in running {
        let data = state.data.get(&session.session_id);
        let ownership = data.and_then(|data| data.ownership.as_ref());
        let writer = ownership
            .and_then(|ownership| ownership.writer.as_ref())
            .map(|writer| {
                format!(
                    "書き込み中（{} · {}）",
                    truncate(&writer.client_id, 12),
                    stamp(&writer.acquired_at)
                )
            })
            .unwrap_or_else(|| {
                if ownership.is_some_and(|ownership| !ownership.node_online) {
                    "ノードが応答していない".to_owned()
                } else {
                    "待機".to_owned()
                }
            });
        body = body.child(kv(
            &truncate(&state.session_title(session), 10),
            &format!(
                "gen {} · {writer}",
                ownership.map(|ownership| ownership.generation).unwrap_or(0)
            ),
            measure::KV_KEY_OPS,
            false,
            k,
        ));
    }
    if state.mode.desktop() {
        body = body
            .child(detail_head("ローカル pi-node（この PC）", None, k))
            .child(kv(
                "プロセス",
                &state.local_node_status.summary(),
                measure::KV_KEY_OPS,
                false,
                k,
            ))
            .child(kv(
                "ログ",
                "~/.pi-nest/logs/pi-node.log",
                measure::KV_KEY_OPS,
                true,
                k,
            ))
            .child(
                row().w_full().mt(space::S4).child(
                    Button::new("ローカル pi-node を再起動")
                        .variant(ButtonVariant::Outline)
                        .on_press(|s: &mut AppState| s.restart_local_node())
                        .build(k),
                ),
            );
    }
    body
}

fn meta_detail(run: &MetaRun, k: &Kit) -> El {
    let duration = crate::view::widgets::seconds_between(&run.started_at, &run.finished_at)
        .map(short_duration)
        .unwrap_or_else(|| "—".to_owned());
    let mut head = row().w_full().gap(space::S3).center_y().child(
        text(truncate(&run.run_id, 28))
            .font(k.ty.mono)
            .color(k.c.text_base),
    );
    head = head.child(if run.status == "ok" {
        badge("ok", Tone::Ok, k)
    } else {
        badge("中断", Tone::Error, k)
    });
    let mut body = col().w_full().gap(space::S1).child(head.mt(0.0));
    body = body
        .child(kv(
            "入力",
            &format!(
                "seq {}–{} · {} 件",
                run.from_seq, run.to_seq, run.event_count
            ),
            measure::KV_KEY_OPS,
            false,
            k,
        ))
        .child(kv(
            "実行",
            &format!(
                "{} – {} · {}",
                stamp(&run.started_at),
                crate::view::widgets::local_time(&run.finished_at),
                duration
            ),
            measure::KV_KEY_OPS,
            false,
            k,
        ))
        .child(kv(
            "モデル",
            run.model.as_deref().unwrap_or("—"),
            measure::KV_KEY_OPS,
            true,
            k,
        ));
    body = body.child(detail_head("Memory patch", None, k));
    if run.memory_put_ids.is_empty() && run.memory_retired_ids.is_empty() {
        body = body.child(muted("この実行は Memory を変更していません".to_owned(), k));
    }
    for id in &run.memory_put_ids {
        body = body.child(
            text(truncate(id, 40))
                .font(k.ty.mono)
                .color(k.c.text_muted)
                .w_full(),
        );
    }
    for id in &run.memory_retired_ids {
        body = body.child(
            text(format!("退役 {}", truncate(id, 34)))
                .font(k.ty.mono)
                .color(k.c.text_faint)
                .w_full(),
        );
    }
    body = body.child(detail_head("harness", None, k));
    body = body
        .child(kv(
            "ブランチ",
            run.branch.as_deref().unwrap_or("—"),
            measure::KV_KEY_OPS,
            true,
            k,
        ))
        .child(kv(
            "commit",
            run.commit.as_deref().unwrap_or("—"),
            measure::KV_KEY_OPS,
            true,
            k,
        ))
        .child(kv("テスト", &run.test, measure::KV_KEY_OPS, false, k))
        .child(kv("Shadow", &run.shadow, measure::KV_KEY_OPS, false, k));
    if let Some(error) = &run.error {
        body = body.child(detail_head("結果", None, k)).child(quote(
            error,
            None,
            k.c.danger.fg,
            color::guard_fill(),
            k,
        ));
    }
    body
}
