//! The ops screen, as the design draws it: a title, four tabs, and a scrolling
//! column of tables with an inspector beside it.
//!
//! This screen is global, not project-scoped: node epochs and harness revisions,
//! the writer lock of running sessions, the Memory each scope holds, and what
//! the meta runner did and where its cursor stands. Everything here is read —
//! no button changes a node, a Memory unit or a run.

use rune::{El, ScrollSpec, col, el, row, spacer, text};
use rune_kit::{Button, ButtonVariant, Kit};

use crate::app::{AppState, OpsSelection, OpsTab};
use crate::model::{
    MemoryScope, MetaCursor, MetaMemoryOp, MetaRun, NodeModels, NodeModelsState, NodeSummary,
    truncate,
};
use crate::tokens::{color, measure, radius, size, space};
use crate::view::icons;
use crate::view::widgets::{
    Tone, badge, chip, dot, kv, kv_el, quote, relative_time, short_duration, stamp,
};

pub fn body(state: &AppState, caption: f32, k: &Kit) -> El {
    col()
        .key("ops")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .child(header(state, caption, k))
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

fn header(state: &AppState, caption: f32, k: &Kit) -> El {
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
    crate::view::widgets::title_bar(
        "ops-head",
        // The same title type as a session's header, so the two screens'
        // titles stand on one line and read as one window's.
        text("運用").font(k.ty.ui_medium).color(k.c.text_base),
        vec![
            // The drawing's "Hub 192.168.1.101 · v0.1.0 · 稼働 3日": where the
            // Hub is, which build, and for how long it has been up.
            text(match &state.hub_info {
                Ok(info) => format!(
                    "Hub {host} · v{} · 稼働 {}",
                    info.version,
                    crate::view::widgets::uptime(&info.started_at, state.wall_now())
                ),
                Err(reason) => format!("Hub {host} · {reason}"),
            })
            .font(k.ty.small)
            .color(k.c.text_muted)
            .shrink()
            .min_w(0.0)
            .truncate(),
        ],
        None,
        caption,
        k,
    )
}

fn tabs(state: &AppState, k: &Kit) -> El {
    let mut tabs = Vec::new();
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
        tabs.push(crate::view::widgets::tab(
            label,
            on,
            &format!("ops-tab:{label}"),
            move |s: &mut AppState, tx| s.set_ops_tab(tab, tx),
            k,
        ));
    }
    crate::view::widgets::tab_strip("ops-tabs", tabs, k)
}

/// The loaded listing as the ops panel reads it: the providers with a
/// credential (the rest is the settings screen's catalogue) and the models.
fn render_listing(block: El, listing: &NodeModels, k: &Kit) -> El {
    let mut block = block;
    // Only providers with a credential: the rest is the catalogue of
    // what could be set up, which belongs to the settings screen.
    for provider in listing.providers.iter().filter(|p| p.auth.configured) {
        let state_text = if provider.auth.configured {
            "接続済み"
        } else {
            "未接続"
        };
        let source = provider
            .auth
            .source
            .clone()
            .unwrap_or_else(|| "—".to_owned());
        block = block.child(kv(
            &format!("provider {}", provider.name),
            &format!("{state_text} · {source}"),
            measure::KV_KEY_OPS,
            false,
            k,
        ));
    }
    for model in listing.models.iter().take(12) {
        let auth = if model.auth.configured {
            ""
        } else {
            "（未接続）"
        };
        let thinking = if model.reasoning && !model.thinking_levels.is_empty() {
            format!(" · {}", model.thinking_levels.join("/"))
        } else {
            String::new()
        };
        block = block.child(kv(
            &format!("model {}", model.id),
            &format!("{}{auth}{thinking}", model.name),
            measure::KV_KEY_OPS,
            false,
            k,
        ));
    }
    block
}

fn column(state: &AppState, k: &Kit) -> El {
    let mut body = col()
        .w_full()
        .grow(1.0)
        .px(space::S5)
        .pb(space::S5)
        .gap(0.0);
    if let Some(alert) = observer_alert(state, k) {
        body = body.child(alert);
    }
    body = match state.ops_tab {
        OpsTab::Overview => body
            .child(nodes_section(state, k))
            .child(meta_section(state, Some(OVERVIEW_RUNS), k))
            .child(memory_table(state, k)),
        OpsTab::Nodes => body
            .child(nodes_section(state, k))
            .child(probe_section(state, k)),
        OpsTab::Meta => body
            .child(cursor_section(state, k))
            .child(meta_section(state, None, k)),
        OpsTab::Memory => body.child(memory_units_table(state, k)),
    };
    col()
        .key("ops-column")
        .grow(1.0)
        .min_w(0.0)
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
    // What failed and the way to it keep their words; the reason (a raw
    // error) is what gives way in a narrow column.
    Some(
        row()
            .key("ops-alert")
            .w_full()
            .min_h(size::HEAD - 14.0)
            .mt(space::S4)
            .px(space::S4)
            .py(space::S2)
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
                .color(k.c.warning.fg)
                .shrink()
                .min_w(0.0)
                .truncate(),
            )
            .child(
                text(reason)
                    .font(k.ty.mono)
                    .color(k.c.text_faint)
                    .grow(1.0)
                    .shrink()
                    .min_w(0.0)
                    .truncate(),
            )
            .child(
                row()
                    .key("ops-alert-open")
                    .role("button")
                    .label("該当セッションの軌跡")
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

/// A section's heading: its title at the left, what it counts at the right.
/// The right side gives way (it truncates) and the title never does; a
/// control at the right (a chip) keeps its size.
fn section_head(title: &str, right: Vec<El>, k: &Kit) -> El {
    let mut line = row()
        .key(format!("ops-section:{title}"))
        .w_full()
        .h(size::SEC + 4.0)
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

/// Quiet text that gives way in a row: it truncates before it pushes
/// anything past the row's edge.
fn muted(value: String, k: &Kit) -> El {
    text(value)
        .font(k.ty.small)
        .color(k.c.text_faint)
        .shrink()
        .min_w(0.0)
        .truncate()
}

fn nodes_section(state: &AppState, k: &Kit) -> El {
    let online = state.nodes.iter().filter(|node| node.online).count();
    let rows = if state.nodes.is_empty() {
        vec![empty_row("ノードが登録されていません", k)]
    } else {
        state
            .nodes
            .iter()
            .map(|node| node_row(state, node, k))
            .collect()
    };
    col()
        .w_full()
        .child(section_head(
            "ノード",
            vec![muted(
                format!("オンライン {online} / {}", state.nodes.len()),
                k,
            )],
            k,
        ))
        .child(table("ops-nodes", NODE_COLUMNS, rows, k))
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
    let mut observer_cell = row().gap(space::S2).center_y();
    if let Some(config) = config {
        // The gate model is what turns the observer on at all, so the column
        // must not claim a mode for an observer that never runs.
        observer_cell = observer_cell.child(
            text(match &config.observer_gate_model {
                Some(_) => config.observer_mode.clone(),
                None => "off".to_owned(),
            })
            .font(k.ty.small)
            .color(if config.observer_gate_model.is_some() {
                k.c.text_base
            } else {
                k.c.text_faint
            }),
        );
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
    // The drawing's ink per column: names and numbers in the body ink, the
    // OS and the epoch quieter.
    table_row(
        NODE_COLUMNS,
        vec![
            dot(if node.online {
                k.c.success.fg
            } else {
                k.c.text_faint
            }),
            cell(node.node_id.clone(), k.c.text_base, k),
            cell(node.host_os.clone(), k.c.text_muted, k),
            mono_cell(node.revision.as_deref().unwrap_or("—"), k.c.text_base, k),
            match probe {
                Some(probe) if probe.ok => badge("合格", Tone::Ok, k),
                Some(_) => badge("失敗", Tone::Error, k),
                None => muted("—".to_owned(), k),
            },
            observer_cell,
            cell(guard, k.c.text_base, k),
            cell(
                state_running_sessions(state, node).to_string(),
                k.c.text_base,
                k,
            ),
            cell(
                relative_time(&node.last_seen_at, state.wall_now()),
                k.c.text_base,
                k,
            ),
            cell(node.epoch.to_string(), k.c.text_muted, k),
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
                .map(|data| data.is_running())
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
        return section.child(empty_row("このノードは probe を報告していません", k));
    };
    let mut rows = col().w_full().gap(space::S1);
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
    let mut rows = col().w_full().gap(space::S1);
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

/// The overview shows the latest runs; the meta tab shows them all.
const OVERVIEW_RUNS: usize = 20;

fn meta_section(state: &AppState, limit: Option<usize>, k: &Kit) -> El {
    let section = col().w_full().child(section_head(
        "meta-runner",
        vec![
            muted("meta/global".to_owned(), k),
            muted(cursor_text(&state.meta_cursor), k),
        ],
        k,
    ));
    if let Some(error) = &state.meta_error {
        return section.child(empty_row(error, k));
    }
    let mut rows = Vec::new();
    if state.meta_runs.is_empty() {
        rows.push(empty_row("まだ実行記録がありません", k));
    }
    let shown = limit.unwrap_or(usize::MAX).min(state.meta_runs.len());
    for run in &state.meta_runs[..shown] {
        rows.push(meta_row(state, run, k));
    }
    if state.meta_runs.len() > shown {
        rows.push(more_row(
            "meta-more",
            &format!(
                "ほか {} 件 · meta タブで一覧",
                state.meta_runs.len() - shown
            ),
            OpsTab::Meta,
            k,
        ));
    }
    section.child(table("ops-meta", META_COLUMNS, rows, k))
}

/// The overview's last row when a table holds more than it shows: how many
/// more, and the tab that lists them all.
fn more_row(key: &str, message: &str, tab: OpsTab, k: &Kit) -> El {
    empty_row(message, k)
        .key(key.to_owned())
        .role("button")
        .label(message.to_owned())
        .hit()
        .hover_fill(k.c.hover)
        .on_press_tx(move |s: &mut AppState, tx| s.set_ops_tab(tab, tx))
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
    let failed = run.status == "failed";
    let dash = || muted("—".to_owned(), k);
    // "project +2 · 置換 1": what the run asserted, by scope kind, then what
    // it retired. A failed run asserted nothing.
    let patch = meta_patch_text(run);
    let harness = match &run.branch {
        Some(branch) => mono_cell(branch, k.c.text_muted, k),
        None if failed => dash(),
        None => muted("変更なし".to_owned(), k),
    };
    let test = match run.test.as_str() {
        "passed" => badge("合格", Tone::Ok, k),
        "failed" => badge("不合格", Tone::Error, k),
        _ => dash(),
    };
    let shadow = match run.shadow.as_str() {
        "error" => badge("エラー", Tone::Error, k),
        "skipped" => dash(),
        other => cell(shadow_text(other), k.c.text_base, k),
    };
    let last = if failed {
        cell(
            run.error
                .as_deref()
                .map(|error| format!("中断 · {}", truncate(error, 20)))
                .unwrap_or_else(|| "中断".to_owned()),
            color::failure_text(),
            k,
        )
    } else {
        run_state_badge(run, k).unwrap_or_else(dash)
    };
    table_row(
        META_COLUMNS,
        vec![
            mono_cell(&run.run_id, k.c.text_base, k),
            cell(format!("{} 件", run.event_count), k.c.text_muted, k),
            cell(
                relative_time(&run.started_at, state.wall_now()),
                k.c.text_muted,
                k,
            ),
            cell(duration, k.c.text_base, k),
            if patch.is_empty() {
                dash()
            } else {
                cell(patch, k.c.text_base, k)
            },
            harness,
            test,
            shadow,
            last,
        ],
        selected,
        move |s: &mut AppState, tx| s.select_ops_run(id.clone(), tx),
    )
}

/// `01a2…0b7e`: event ids share their time prefix, so the drawing keeps both
/// ends of one, where two ids differ.
fn edge_id(id: &str) -> String {
    let chars: Vec<char> = id.chars().collect();
    if chars.len() <= 9 {
        return id.to_owned();
    }
    let head: String = chars[..4].iter().collect();
    let tail: String = chars[chars.len() - 4..].iter().collect();
    format!("{head}…{tail}")
}

/// The record's Shadow outcome, as the screen says it.
fn shadow_text(shadow: &str) -> &'static str {
    match shadow {
        "identical" => "差分なし",
        "different" => "差分あり",
        "error" => "エラー",
        _ => "—",
    }
}

/// Where a run stands: 中断 when it failed, its promotion when it made a
/// branch, nothing for a run that touched only Memory.
fn run_state_badge(run: &MetaRun, k: &Kit) -> Option<El> {
    if run.status == "failed" {
        return Some(badge("中断", Tone::Error, k));
    }
    match run.promotion.as_str() {
        "pending" => Some(badge("確認待ち", Tone::Warn, k)),
        "rejected" => Some(badge("却下", Tone::Error, k)),
        _ => None,
    }
}

/// The Memory patch column, as the drawing writes it: `project +2 · 置換 1`
/// — puts counted per scope kind, then how many earlier units they replace.
fn meta_patch_text(run: &MetaRun) -> String {
    let mut global = 0;
    let mut project = 0;
    let mut replaced = 0;
    for op in &run.memory_ops {
        if let MetaMemoryOp::Put {
            scope, supersedes, ..
        } = op
        {
            if scope == "global" {
                global += 1;
            } else {
                project += 1;
            }
            replaced += supersedes.len();
        }
    }
    let mut parts = Vec::new();
    if global > 0 {
        parts.push(format!("global +{global}"));
    }
    if project > 0 {
        parts.push(format!("project +{project}"));
    }
    if replaced > 0 {
        parts.push(format!("置換 {replaced}"));
    }
    parts.join(" · ")
}

fn memory_summary_line(state: &AppState) -> (usize, String, Option<String>) {
    let active_units: usize = state
        .memory
        .iter()
        .flat_map(|scope| scope.units.iter())
        .filter(|unit| unit.superseded_by.is_none())
        .count();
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
        .flat_map(|scope| scope.units.iter())
        .filter(|unit| unit.superseded_by.is_none())
        .count();
    let projects = active_units - globals;
    (
        active_units,
        format!(
            "現役 global {globals} · project {projects} · 置換済み {replaced} · 廃止 {retired}"
        ),
        updated,
    )
}

fn memory_table(state: &AppState, k: &Kit) -> El {
    let (active_units, summary, updated) = memory_summary_line(state);
    let section = col().w_full().child(section_head(
        "Memory",
        vec![
            muted(summary, k),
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
        return section.child(empty_row(error, k));
    }
    let mut rows = Vec::new();
    if state.memory.is_empty() {
        rows.push(empty_row("Memory はまだ空です", k));
    }
    let mut shown = 0;
    for scope in &state.memory {
        for unit in scope
            .units
            .iter()
            .filter(|unit| unit.superseded_by.is_none())
            .take(4)
        {
            shown += 1;
            let unit_id = unit.id.clone();
            let unit_scope = scope.scope.clone();
            let selected = matches!(
                &state.ops_selected,
                Some(OpsSelection::MemoryUnit { scope, id }) if scope == &unit_scope && id == &unit_id
            );
            rows.push(
                table_row(
                    MEMORY_COLUMNS,
                    vec![
                        cell(scope_label(state, &scope.scope), k.c.text_muted, k),
                        mono_cell(&unit.id, k.c.text_base, k),
                        cell(unit.content.replace('\n', " "), k.c.text_base, k),
                        cell(unit.evidence_count.to_string(), k.c.text_base, k),
                        cell(
                            relative_time(&unit.unit_time, state.wall_now()),
                            k.c.text_muted,
                            k,
                        ),
                    ],
                    selected,
                    move |s: &mut AppState, tx| {
                        s.select_memory_unit(unit_scope.clone(), unit_id.clone(), tx)
                    },
                )
                .key(format!("memory-unit-{}", unit.id)),
            );
        }
    }
    if active_units > shown {
        rows.push(more_row(
            "memory-more",
            &format!(
                "ほか {} ユニット · Memory タブで検索・絞り込み",
                active_units - shown
            ),
            OpsTab::Memory,
            k,
        ));
    }
    section.child(table("ops-memory", MEMORY_COLUMNS, rows, k))
}

/// `project:<id>` as the drawing writes it: the project's name.
fn scope_label(state: &AppState, scope: &str) -> String {
    match scope.strip_prefix("project:") {
        Some(id) => state
            .project_name(Some(id))
            .unwrap_or_else(|| crate::model::short_id(id)),
        None => scope.to_owned(),
    }
}

fn memory_units_table(state: &AppState, k: &Kit) -> El {
    let (_, summary, updated) = memory_summary_line(state);
    let history_count: usize = state
        .memory
        .iter()
        .map(|scope| {
            scope
                .units
                .iter()
                .filter(|unit| unit.superseded_by.is_some())
                .count()
                + scope.tombstones.len()
        })
        .sum();
    let mut meta = format!("{summary} · 読み取り専用");
    if let Some(ts) = updated {
        meta = format!(
            "{meta} · 最終更新 {}",
            crate::view::widgets::local_time(&ts)
        );
    }
    let mut right = vec![muted(meta, k)];
    if history_count > 0 {
        let label = if state.ops_show_retired_memory {
            format!("退役・廃止を隠す ({history_count})")
        } else {
            format!("退役・廃止を表示 ({history_count})")
        };
        right.push(
            chip(
                label,
                state.ops_show_retired_memory,
                false,
                k,
                "memory-toggle-retired",
            )
            .on_press(|s: &mut AppState| s.toggle_ops_show_retired_memory()),
        );
    }
    let mut section = col().w_full().child(section_head("Memory", right, k));
    if let Some(error) = &state.memory_error {
        return section.child(empty_row(error, k));
    }
    if state.memory.is_empty() {
        return section.child(empty_row("Memory はまだ空です", k));
    }
    for scope in &state.memory {
        section = section.child(scope_units(state, scope, k));
    }
    let has_visible = state.memory.iter().any(|scope| {
        scope
            .units
            .iter()
            .any(|unit| state.ops_show_retired_memory || unit.superseded_by.is_none())
            || (state.ops_show_retired_memory && !scope.tombstones.is_empty())
    });
    if !has_visible {
        section = section.child(empty_row("現役のユニットはありません", k));
    }
    section
}

fn scope_units(state: &AppState, scope: &MemoryScope, k: &Kit) -> El {
    let active_count = scope
        .units
        .iter()
        .filter(|unit| unit.superseded_by.is_none())
        .count();
    let mut rows = col().w_full().child(
        row()
            .w_full()
            .px(space::S3)
            .h(size::FOLD)
            .gap(space::S3)
            .center_y()
            .child(
                text(scope.scope.clone())
                    .font(k.ty.small_medium)
                    .color(k.c.text_base)
                    .shrink()
                    .min_w(0.0)
                    .truncate(),
            )
            .child(fixed(format!("現役 {active_count}"), k))
            .child(fixed(format!("rev {}", scope.revision), k))
            .child(fixed(format!("patch {}", scope.applied_patches), k)),
    );
    for unit in &scope.units {
        if !state.ops_show_retired_memory && unit.superseded_by.is_some() {
            continue;
        }
        let retired = unit.superseded_by.is_some();
        let id_ink = if retired {
            k.c.text_faint
        } else {
            k.c.text_base
        };
        let content_ink = if retired {
            k.c.text_faint
        } else {
            k.c.text_muted
        };
        let unit_id = unit.id.clone();
        let unit_scope = scope.scope.clone();
        let selected = matches!(
            &state.ops_selected,
            Some(OpsSelection::MemoryUnit { scope, id }) if scope == &unit_scope && id == &unit_id
        );
        rows = rows.child(
            row()
                .key(format!("memory-unit-full-{}", unit.id))
                .w_full()
                .min_h(size::ROW)
                .px(space::S3)
                .gap(space::S3)
                .center_y()
                .fill(if selected { k.c.pressed } else { k.c.page })
                .hover_fill(k.c.hover)
                .on_press_tx(move |s: &mut AppState, tx| {
                    s.select_memory_unit(unit_scope.clone(), unit_id.clone(), tx)
                })
                .child(mono_cell(&unit.id, id_ink, k).w_frac(UNIT_ID_SHARE))
                .child(
                    text(
                        unit.content
                            .split_whitespace()
                            .collect::<Vec<_>>()
                            .join(" "),
                    )
                    .font(k.ty.small)
                    .color(content_ink)
                    .grow(1.0)
                    .min_w(0.0)
                    .truncate(),
                )
                .child(fixed(format!("根拠 {}", unit.evidence_count), k))
                .child(fixed(
                    if retired {
                        "退役".to_owned()
                    } else {
                        relative_time(&unit.unit_time, state.wall_now())
                    },
                    k,
                )),
        );
    }
    if state.ops_show_retired_memory {
        for tombstone in &scope.tombstones {
            rows = rows.child(
                row()
                    .key(format!("memory-tombstone-{}", tombstone.id))
                    .w_full()
                    .h(size::ROW)
                    .px(space::S3)
                    .gap(space::S3)
                    .center_y()
                    .child(mono_cell(&tombstone.id, k.c.text_faint, k).w_frac(UNIT_ID_SHARE))
                    .child(
                        text(
                            tombstone
                                .reason
                                .split_whitespace()
                                .collect::<Vec<_>>()
                                .join(" "),
                        )
                        .font(k.ty.small)
                        .color(k.c.text_faint)
                        .grow(1.0)
                        .min_w(0.0)
                        .truncate(),
                    )
                    .child(fixed("廃止".to_owned(), k))
                    .child(fixed(
                        relative_time(&tombstone.retired_at, state.wall_now()),
                        k,
                    )),
            );
        }
    }
    rows
}

/// A table's row that says something instead of listing it (nothing yet, an
/// error, how many more): its text starts where the cells' text does and sits
/// on the row's middle; a long message wraps and the row grows with it.
fn empty_row(message: &str, k: &Kit) -> El {
    row()
        .w_full()
        .min_h(size::ROW)
        .px(space::S3)
        .py(space::S2)
        .center_y()
        .child(
            text(message)
                .font(k.ty.small)
                .color(k.c.text_faint)
                .grow(1.0)
                .min_w(0.0)
                .wrap_anywhere(),
        )
}

/// One column of a table: its title, its share of the row, and the least it
/// may take.
struct Column {
    title: &'static str,
    /// The `th`/`td` box as the drawing's browser laid it out at 1440, 8pt
    /// padding on both sides included: the column's weight, so the table
    /// keeps the drawing's proportions at any width.
    drawn: f32,
    /// The narrowest the box gets: its title whole, and room for what the
    /// column holds (a badge, a two-digit count). Below the sum of these the
    /// table scrolls sideways instead of cutting a title or stacking cells.
    least: f32,
}

const fn col_spec(title: &'static str, drawn: f32, least: f32) -> Column {
    Column {
        title,
        drawn,
        least,
    }
}

/// The tables' columns. One list feeds the header and every row, so a column
/// cannot drift from its title.
/// The tables' columns, as the drawing's 736-point row divides them (the
/// last column is what that row left it). One list feeds the header and every
/// row, so a column cannot drift from its title.
const NODE_COLUMNS: &[Column] = &[
    col_spec("", 23.0, 23.0),
    col_spec("ノード", 69.0, 72.0),
    col_spec("OS", 66.0, 56.0),
    col_spec("harness revision", 99.0, 104.0),
    col_spec("起動時 probe", 82.0, 84.0),
    col_spec("observer", 139.0, 150.0),
    col_spec("guard", 102.0, 96.0),
    col_spec("実行中", 49.0, 52.0),
    col_spec("最終応答", 60.0, 62.0),
    col_spec("epoch", 47.0, 50.0),
];
const META_COLUMNS: &[Column] = &[
    col_spec("実行", 119.0, 104.0),
    col_spec("範囲", 53.0, 52.0),
    col_spec("開始", 48.0, 48.0),
    col_spec("所要", 62.0, 56.0),
    col_spec("Memory patch", 122.0, 120.0),
    col_spec("harness", 112.0, 96.0),
    col_spec("テスト", 52.0, 52.0),
    col_spec("Shadow", 67.0, 66.0),
    col_spec("昇格", 101.0, 76.0),
];
const MEMORY_COLUMNS: &[Column] = &[
    col_spec("スコープ", 60.0, 64.0),
    col_spec("ユニット", 228.0, 160.0),
    col_spec("内容", 362.0, 160.0),
    col_spec("根拠", 38.0, 40.0),
    col_spec("更新", 48.0, 44.0),
];

/// The narrowest a table's row gets: every column at its least.
fn table_min(columns: &[Column]) -> f32 {
    columns.iter().map(|column| column.least).sum()
}

/// One table cell box: a share of the row's width in the drawing's
/// proportion (every column's basis is 0 and its weight its drawn width, so
/// the shares hold at any width and the row is filled), never under the
/// column's least, with the drawing's 8pt side padding.
fn column_box(column: &Column, content: El) -> El {
    row()
        .px(space::S3)
        .center_y()
        .grow(column.drawn)
        .min_w(column.least)
        .child(content)
}

/// A table: its header and rows in a box at least as wide as its columns
/// need. A window narrower than that scrolls the table sideways, so no title
/// is cut and no cell sits on its neighbour.
fn table(key: &str, columns: &[Column], rows: Vec<El>, k: &Kit) -> El {
    let mut header = row()
        .w_full()
        .h(size::TH)
        .center_y()
        .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k.c.border_base);
    for column in columns {
        header = header.child(column_box(
            column,
            text(column.title).font(k.ty.small).color(k.c.text_faint),
        ));
    }
    // The scroller needs its own width bound: as a flex item it would
    // otherwise take its content's width and push the column (and the
    // alert and headings beside it) out with it.
    // The scroller's content is at least the viewport's width (Rune's
    // `min-width: 100%`) and at least the columns' least: a wide window fills
    // the row in the drawing's proportions, a narrow one scrolls. The table
    // states its least as a fixed strut, since a min width of its own would
    // replace the 100% floor.
    row()
        .key(key.to_owned())
        .w_full()
        .min_w(0.0)
        .scroll_x()
        .child(
            col()
                .w_full()
                .child(el().w(table_min(columns)).h(0.0))
                .child(header)
                .children(rows),
        )
}

fn table_row(
    columns: &[Column],
    cells: Vec<El>,
    selected: bool,
    on_press: impl Fn(&mut AppState, &mut rune::Tx) + 'static,
) -> El {
    assert_eq!(
        columns.len(),
        cells.len(),
        "a table row must fill exactly its table's columns"
    );
    let mut line = row()
        .w_full()
        .h(size::ROW)
        .center_y()
        .fill(if selected { k_selected() } else { k_none() })
        .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k_line())
        .on_press_tx(on_press);
    for (column, cell_el) in columns.iter().zip(cells) {
        line = line.child(column_box(column, cell_el));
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

/// Quiet text that keeps its width: a count or a time at a row's right end.
fn fixed(value: String, k: &Kit) -> El {
    text(value).font(k.ty.small).color(k.c.text_faint)
}

/// The unit list's id column: the share the overview table gives its unit
/// column, so both lists start their content at about the same place.
const UNIT_ID_SHARE: f32 = 0.32;

fn cell(value: impl Into<String>, ink: rune::Color, k: &Kit) -> El {
    text(value.into()).font(k.ty.small).color(ink).truncate()
}

/// A Memory unit read whole: its id, scope, what it says, and what it rests
/// on. The tables give one line to each; this is where the rest is.
fn memory_unit_detail(state: &AppState, scope: &str, id: &str, k: &Kit) -> El {
    let found = state
        .memory
        .iter()
        .find(|candidate| candidate.scope == scope)
        .and_then(|found| found.units.iter().find(|unit| unit.id == id));
    let mut body = col().w_full().gap(space::S1);
    let Some(unit) = found else {
        return body.child(muted(
            "このユニットは Memory にもうありません".to_owned(),
            k,
        ));
    };
    body = body
        .child(
            text(unit.id.clone())
                .font(k.ty.mono)
                .color(k.c.text_base)
                .selectable(true)
                .wrap_anywhere(),
        )
        .child(kv(
            "スコープ",
            &scope_label(state, scope),
            measure::KV_KEY_OPS,
            false,
            k,
        ))
        .child(kv(
            "根拠",
            &format!("{} 件", unit.evidence_count),
            measure::KV_KEY_OPS,
            false,
            k,
        ))
        .child(kv(
            "更新",
            &crate::view::widgets::local_date_time(&unit.unit_time),
            measure::KV_KEY_OPS,
            false,
            k,
        ));
    if let Some(by) = &unit.superseded_by {
        body = body.child(kv("置換先", by, measure::KV_KEY_OPS, true, k));
    }
    body = body.child(detail_head("内容", None, k)).child(
        text(unit.content.clone())
            .font(k.ty.small.lh(size::KV_LINE))
            .color(k.c.text_base)
            .w_full()
            .selectable(true)
            .wrap_anywhere(),
    );
    if !unit.sources.is_empty() {
        body = body.child(detail_head_with(
            "根拠",
            &format!("{} 件", unit.sources.len()),
            k,
        ));
        for source in &unit.sources {
            body = body.child(evidence_quote(
                state,
                &source.quote,
                &source.event_id,
                source.session_id.as_deref(),
                source.actor.as_deref(),
                &source.stated_at,
                k,
            ));
        }
    }
    body
}

/// A cited quote from an event, clickable to jump to that message in the
/// trajectory whenever its session is known.
fn evidence_quote(
    state: &AppState,
    quote_text: &str,
    event_id: &str,
    session_id: Option<&str>,
    actor: Option<&str>,
    stated_at: &str,
    k: &Kit,
) -> El {
    let when = crate::view::widgets::local_date_time(stated_at);
    let speaker = actor.map(|raw| match raw {
        "user" => "人間",
        "agent" => "エージェント",
        other => other,
    });
    if let Some(session_id) = session_id {
        let raw_title = state
            .sessions
            .iter()
            .find(|summary| summary.session_id == session_id)
            .map(|summary| state.session_title(summary))
            .unwrap_or_else(|| crate::model::short_id(session_id));
        let title = truncate(
            &raw_title.split_whitespace().collect::<Vec<_>>().join(" "),
            24,
        );
        let source_line = match speaker {
            Some(speaker) => format!("{speaker} · {when} · {title} →"),
            None => format!("{when} · {title} →"),
        };
        let session = session_id.to_owned();
        let event = event_id.to_owned();
        quote(
            &format!("「{quote_text}」"),
            Some(&source_line),
            k.c.text_faint,
            k.c.layer_02,
            k,
        )
        .on_press_tx(move |s: &mut AppState, tx| {
            s.open_event_in_trajectory(session.clone(), event.clone(), tx)
        })
    } else {
        let source_line = match speaker {
            Some(speaker) => format!("{speaker} · {when} · {}", crate::model::short_id(event_id)),
            None => format!("{when} · {}", crate::model::short_id(event_id)),
        };
        quote(
            &format!("「{quote_text}」"),
            Some(&source_line),
            k.c.text_faint,
            k.c.layer_02,
            k,
        )
    }
}

fn mono_cell(value: &str, ink: rune::Color, k: &Kit) -> El {
    text(value).font(k.ty.mono).color(ink).truncate()
}

fn inspector(state: &AppState, k: &Kit) -> El {
    let mut body = col().w_full().gap(space::S1);
    match &state.ops_selected {
        Some(OpsSelection::MetaRun(run_id)) => {
            let run = state.meta_runs.iter().find(|run| &run.run_id == run_id);
            body = match run {
                Some(run) => meta_detail(state, run, k),
                None => body.child(
                    text("この実行記録はまだ読み込まれていません")
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                ),
            };
        }
        Some(OpsSelection::MemoryUnit { scope, id }) => {
            body = memory_unit_detail(state, scope, id, k);
        }
        Some(OpsSelection::Node(_)) | None => body = node_detail(state, k),
    }
    // The inspector keeps the drawing's 400 while the window has room and
    // gives way (to a reading width of its own) before the tables do.
    col()
        .key("ops-detail")
        .w(measure::OPS_DETAIL)
        .shrink()
        .min_w(measure::DETAIL_MIN)
        .min_h(0.0)
        .border_sides([0.0, 0.0, 0.0, size::HAIRLINE], k.c.border_base)
        .fill(k.c.bg_base)
        .scroll(ScrollSpec::default())
        // The inset is the content's, so it is there at the scroll's end too.
        .child(body.padding(space::S4))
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

/// A heading with a quiet note after it: `Memory patch  project · 2 件`.
fn detail_head_with(title: &str, note: &str, k: &Kit) -> El {
    detail_head(title, None, k).child(muted(note.to_owned(), k))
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
            &relative_time(&node.last_seen_at, state.wall_now()),
            measure::KV_KEY_OPS,
            false,
            k,
        ));
    for project in &node.projects {
        body = body.child(kv(
            if project.project_id.is_empty() {
                "プロジェクト"
            } else {
                &project.project_id
            },
            project.local_path.as_deref().unwrap_or("—"),
            measure::KV_KEY_OPS,
            false,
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
            .child(kv(
                "observer",
                &match &config.observer_gate_model {
                    Some(_) => config.observer_mode.clone(),
                    None => format!("{} · off", config.observer_mode),
                },
                measure::KV_KEY_OPS,
                false,
                k,
            ))
            .child(kv(
                "gate",
                config.observer_gate_model.as_deref().unwrap_or("未設定"),
                measure::KV_KEY_OPS,
                true,
                k,
            ))
            .child(kv(
                "判定",
                config.observer_model.as_deref().unwrap_or("セッション"),
                measure::KV_KEY_OPS,
                true,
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
                        config.guard_allow.join(", ")
                    }
                ),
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
                .map(|data| data.is_running())
                .unwrap_or(false)
        })
        .collect();
    body =
        body.child(models_panel(state, node, k))
            .child(detail_head("実行中のセッション", None, k));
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
    // Only a window that supervises a node of its own has one to show; a
    // disabled supervisor (verification runs, --no-local-node) has nothing.
    if !matches!(
        state.local_node_status,
        crate::local_node::LocalNodeStatus::Disabled(_)
    ) {
        body = body
            .child(detail_head("ローカル pi-node（この PC）", None, k))
            .child(kv_el(
                "プロセス",
                text(state.local_node_status.summary())
                    .font(k.ty.small.lh(size::KV_LINE))
                    .color(if state.local_node_status.is_failing() {
                        k.c.danger.fg
                    } else {
                        k.c.text_base
                    })
                    .wrap_anywhere(),
                measure::KV_KEY_OPS,
                k,
            ))
            // A path cut short points nowhere, so it wraps; the button
            // carries it to a terminal or an editor.
            .child(kv(
                "ログ",
                &crate::local_node::log_path().display().to_string(),
                measure::KV_KEY_OPS,
                true,
                k,
            ))
            .child(
                row()
                    .w_full()
                    .mt(space::S4)
                    .gap(space::S3)
                    .flex_wrap()
                    .child(
                        Button::new("ローカル pi-node を再起動")
                            .variant(ButtonVariant::Outline)
                            .on_press(|s: &mut AppState| s.restart_local_node())
                            .build(k),
                    )
                    .child(
                        Button::new("ログのパスをコピー")
                            .variant(ButtonVariant::Ghost)
                            .on_press_tx(|_: &mut AppState, tx| {
                                tx.copy(crate::local_node::log_path().display().to_string())
                            })
                            .build(k),
                    ),
            );
    }
    body
}

/// The node's model and provider-auth panel. Read-only here: a credential is
/// managed on the machine that stores it, so a remote node's list says what
/// runs and never how to change it.
fn models_panel(state: &AppState, node: &NodeSummary, k: &Kit) -> El {
    let mut block = col().w_full().gap(space::S1);
    let open = state.node_models_open.as_deref() == Some(node.node_id.as_str());
    let button_label = if open {
        "閉じる"
    } else {
        "モデルと認証を読む"
    };
    let mut head = row().w_full().gap(space::S3).center_y();
    head = head.child(
        Button::new(button_label)
            .variant(ButtonVariant::Outline)
            .disabled(!node.online)
            .on_press_tx({
                let node_id = node.node_id.clone();
                move |s: &mut AppState, tx| {
                    if s.node_models_open.as_deref() == Some(node_id.as_str()) {
                        s.node_models_open = None;
                        return;
                    }
                    s.node_models_open = Some(node_id.clone());
                    s.request_node_models(node_id.clone());
                    let _ = tx;
                }
            })
            .build(k),
    );
    block = block
        .child(detail_head("モデルと認証", None, k))
        .child(head);
    if !open {
        return block;
    }
    let models = state.node_models_of(&node.node_id);
    // The one status line the listing states (loading, failed, empty).
    match models.as_ref().and_then(|m| m.status_line()) {
        Some(status) if matches!(models, Some(NodeModelsState::Failed(_))) => {
            block = block.child(
                text(status)
                    .font(k.ty.small)
                    .color(k.c.warning.fg)
                    .wrap_anywhere(),
            );
        }
        Some(status) => {
            block = block.child(muted(status, k));
        }
        None => {
            let listing = models
                .and_then(|m| m.loaded())
                .expect("status_line was None");
            block = render_listing(block, listing, k);
        }
    }
    block
}
fn memory_patch_detail(state: &AppState, run: &MetaRun, k: &Kit) -> El {
    let puts: Vec<_> = run
        .memory_ops
        .iter()
        .filter_map(|op| match op {
            MetaMemoryOp::Put {
                id,
                scope,
                supersedes,
                sources,
            } => Some((id, scope, supersedes, sources)),
            MetaMemoryOp::Retire { .. } => None,
        })
        .collect();
    let retires: Vec<_> = run
        .memory_ops
        .iter()
        .filter_map(|op| match op {
            MetaMemoryOp::Retire { id, reason } => Some((id, reason)),
            MetaMemoryOp::Put { .. } => None,
        })
        .collect();
    let scopes: std::collections::BTreeSet<String> = puts
        .iter()
        .map(|(_, scope, _, _)| scope_label(state, scope))
        .collect();
    let added_count = puts
        .iter()
        .filter(|(_, _, supersedes, _)| supersedes.is_empty())
        .count();
    let replaced_count = puts.len() - added_count;
    let mut summary_parts = Vec::new();
    if !scopes.is_empty() {
        summary_parts.push(scopes.into_iter().collect::<Vec<_>>().join(", "));
    }
    if added_count > 0 {
        summary_parts.push(format!("追加 {added_count}"));
    }
    if replaced_count > 0 {
        summary_parts.push(format!("置換 {replaced_count}"));
    }
    if !retires.is_empty() {
        summary_parts.push(format!("廃止 {}", retires.len()));
    }
    let heading = if summary_parts.is_empty() {
        detail_head("Memory patch", None, k)
    } else {
        detail_head_with("Memory patch", &summary_parts.join(" · "), k)
    };
    let mut block = col().w_full().gap(space::S1).child(heading);
    if puts.is_empty() && retires.is_empty() {
        return block.child(muted("この実行は Memory を変更していません".to_owned(), k));
    }
    let has_puts = !puts.is_empty();
    for (index, (id, scope, supersedes, sources)) in puts.into_iter().enumerate() {
        let is_replace = !supersedes.is_empty();
        let op_badge = if is_replace {
            badge("置換", Tone::Active, k)
        } else {
            badge("追加", Tone::Ok, k)
        };
        let header = row()
            .w_full()
            .gap(space::S2)
            .center_y()
            .child(op_badge)
            .child(
                text(id.clone())
                    .font(k.ty.mono)
                    .color(k.c.text_base)
                    .grow(1.0)
                    .min_w(0.0)
                    .wrap_anywhere(),
            );
        block = block.child(if index > 0 {
            header.mt(space::S3)
        } else {
            header
        });
        for old in supersedes {
            block = block.child(
                text(format!("← 置換 {old}"))
                    .font(k.ty.small)
                    .color(k.c.text_faint)
                    .w_full()
                    .wrap_anywhere(),
            );
        }
        if let Some(stored) = state
            .memory
            .iter()
            .find(|candidate| candidate.scope == *scope)
            .and_then(|found| found.units.iter().find(|candidate| candidate.id == *id))
        {
            block = block.child(
                text(stored.content.clone())
                    .font(k.ty.small.lh(size::KV_LINE))
                    .color(k.c.text_base)
                    .w_full()
                    .wrap_anywhere(),
            );
        }
        if !sources.is_empty() {
            block = block.child(
                text(format!("根拠 ({})", sources.len()))
                    .font(k.ty.small)
                    .color(k.c.text_faint)
                    .mt(space::S1),
            );
        }
        for source in sources {
            block = block.child(evidence_quote(
                state,
                &source.quote,
                &source.event_id,
                Some(&source.session_id),
                Some(&source.actor),
                &source.stated_at,
                k,
            ));
        }
    }
    for (index, (id, reason)) in retires.into_iter().enumerate() {
        let header = row()
            .w_full()
            .gap(space::S2)
            .center_y()
            .child(badge("廃止", Tone::Warn, k))
            .child(
                text(id.clone())
                    .font(k.ty.mono)
                    .color(k.c.text_muted)
                    .grow(1.0)
                    .min_w(0.0)
                    .wrap_anywhere(),
            );
        block = block
            .child(if has_puts || index > 0 {
                header.mt(space::S3)
            } else {
                header
            })
            .child(
                text(format!("理由: {reason}"))
                    .font(k.ty.small.lh(size::KV_LINE))
                    .color(k.c.text_faint)
                    .w_full()
                    .wrap_anywhere(),
            );
    }
    block
}

/// The drawing's harness block: the branch, the commit and its size, the
/// test with its command and time, the Shadow comparison, the report.
fn harness_detail(run: &MetaRun, k: &Kit) -> El {
    let mut commit = run.commit.clone().unwrap_or_else(|| "—".to_owned());
    commit.truncate(7);
    if let Some(diff) = &run.diff {
        commit = format!(
            "{commit} · {} files +{} −{}",
            diff.files, diff.insertions, diff.deletions
        );
    }
    let test_line = {
        let mut line = row().gap(space::S2).center_y();
        line = line.child(match run.test.as_str() {
            "passed" => badge("合格", Tone::Ok, k),
            "failed" => badge("不合格", Tone::Error, k),
            _ => muted("—".to_owned(), k),
        });
        if let Some(command) = &run.test_command {
            let took = run
                .test_ms
                .map(|ms| format!(" · {}", short_duration((ms / 1000) as i64)))
                .unwrap_or_default();
            line = line.child(
                text(format!("{command}{took}"))
                    .font(k.ty.small)
                    .color(k.c.text_base),
            );
        }
        line
    };
    let mut block = col()
        .w_full()
        .gap(space::S1)
        .child(detail_head("harness", None, k))
        .child(kv(
            "ブランチ",
            run.branch.as_deref().unwrap_or("—"),
            measure::KV_KEY_OPS,
            true,
            k,
        ))
        .child(kv("commit", &commit, measure::KV_KEY_OPS, true, k))
        .child(kv_el("テスト", test_line, measure::KV_KEY_OPS, k))
        .child(kv(
            "Shadow",
            shadow_text(&run.shadow),
            measure::KV_KEY_OPS,
            false,
            k,
        ));
    if let Some(report) = &run.report {
        block = block.child(kv("レポート", report, measure::KV_KEY_OPS, true, k));
    }
    block
}

fn meta_detail(state: &AppState, run: &MetaRun, k: &Kit) -> El {
    let duration = crate::view::widgets::seconds_between(&run.started_at, &run.finished_at)
        .map(short_duration)
        .unwrap_or_else(|| "—".to_owned());
    let mut head = row().w_full().gap(space::S3).center_y().child(
        text(truncate(&run.run_id, 28))
            .font(k.ty.mono)
            .color(k.c.text_base),
    );
    // The drawing heads the detail with where the run stands: its promotion
    // when it made a branch, 中断 when it failed, nothing to say otherwise.
    if let Some(state_badge) = run_state_badge(run, k) {
        head = head.child(state_badge);
    }
    let mut body = col().w_full().gap(space::S1).child(head.mt(0.0));
    // 入力 / 実行 / カーソル, as the drawing's first block.
    let mut ran = format!(
        "{} – {} · {}",
        stamp(&run.started_at),
        stamp(&run.finished_at),
        duration
    );
    if let Some(turn) = &run.turn {
        ran = format!(
            "{ran} · {} · {} tok",
            turn.model,
            crate::model::short_tokens(turn.total_tokens)
        );
    }
    body = body
        .child(kv(
            "入力",
            &format!(
                "seq {}–{} · {} 件 · {} セッション",
                run.from_seq, run.to_seq, run.event_count, run.session_count
            ),
            measure::KV_KEY_OPS,
            false,
            k,
        ))
        .child(kv_el(
            "実行",
            text(ran)
                .font(k.ty.small.lh(size::KV_LINE))
                .color(k.c.text_base)
                .wrap_anywhere(),
            measure::KV_KEY_OPS,
            k,
        ))
        .child(kv(
            "カーソル",
            &format!(
                "{} → {}",
                edge_id(&run.from_event_id),
                edge_id(&run.to_event_id)
            ),
            measure::KV_KEY_OPS,
            true,
            k,
        ));
    body = body.child(memory_patch_detail(state, run, k));
    if run.harness == "branch" {
        body = body.child(harness_detail(run, k));
    }
    if let Some(turn) = &run.turn {
        let tools = turn
            .tools
            .iter()
            .map(|(name, count)| format!("{name} {}", count.as_u64().unwrap_or(0)))
            .collect::<Vec<_>>()
            .join(" · ");
        body = body.child(detail_head("meta の会話", None, k)).child(kv_el(
            "ツール",
            text(if tools.is_empty() {
                "なし".to_owned()
            } else {
                tools
            })
            .font(k.ty.small.lh(size::KV_LINE))
            .color(k.c.text_base)
            .wrap_anywhere(),
            measure::KV_KEY_OPS,
            k,
        ));
    }
    if let Some(error) = &run.error {
        body = body.child(detail_head("結果", None, k)).child(quote(
            error,
            None,
            k.c.danger.fg,
            color::guard_fill(),
            k,
        ));
    }
    // The run is read where its input begins: the first event it processed,
    // in the session that event belongs to.
    let session = run.from_session_id.clone();
    let event = run.from_event_id.clone();
    body = body.child(
        row().w_full().mt(space::S3).child(
            Button::new("軌跡で開く")
                .variant(ButtonVariant::Neutral)
                .on_press_tx(move |s: &mut AppState, tx| {
                    s.open_event_in_trajectory(session.clone(), event.clone(), tx)
                })
                .build(k)
                .key("meta-open-trajectory"),
        ),
    );
    body
}
