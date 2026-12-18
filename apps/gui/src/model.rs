//! Canonical Hub events and the transcript model derived from them.
//!
//! Every event is one normalized record from `packages/shared/src/events.ts`.
//! The GUI reads those records directly and keeps only the transient live
//! overlay from `session.stream` alongside them.

use std::collections::{HashMap, HashSet};

use serde::Deserialize;
use serde_json::Value;

#[allow(dead_code)]
#[derive(Clone, Debug, Default, Deserialize)]
pub struct EventMeta {
    #[serde(default)]
    pub node_id: String,
    #[serde(default)]
    pub host_os: String,
    #[serde(default)]
    pub project_id: Option<String>,
    #[serde(default)]
    pub git_head: Option<String>,
}

#[allow(dead_code)]
#[derive(Clone, Debug, Deserialize)]
pub struct CanonicalEvent {
    pub event_id: String,
    pub session_id: String,
    #[serde(default)]
    pub parent_session_id: Option<String>,
    pub ts: String,
    pub actor: String,
    pub kind: String,
    #[serde(default)]
    pub payload: Value,
    #[serde(default)]
    pub meta: EventMeta,
    #[serde(default)]
    pub seq: Option<u64>,
}

#[derive(Clone, Debug, Default, Deserialize)]
pub struct NodeProject {
    #[serde(default)]
    pub project_id: String,
    #[serde(default)]
    pub local_path: Option<String>,
}

#[allow(dead_code)]
#[derive(Clone, Debug, Default, Deserialize)]
pub struct PermissionOption {
    #[serde(default)]
    pub option_id: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub kind: String,
}

#[derive(Clone, Debug, Default, Deserialize)]
pub struct PendingPermission {
    #[serde(default)]
    pub session_id: String,
    #[serde(default)]
    pub request_id: String,
    #[serde(default)]
    pub tool_name: String,
    #[serde(default)]
    pub title: String,
    #[serde(default)]
    pub description: Option<String>,
    #[serde(default)]
    pub command: Option<String>,
    #[serde(default)]
    pub options: Vec<PermissionOption>,
}

#[derive(Clone, Debug, Default, Deserialize)]
pub struct NodeSummary {
    #[serde(default)]
    pub node_id: String,
    #[serde(default)]
    pub host_os: String,
    #[serde(default)]
    pub online: bool,
    #[serde(default)]
    pub projects: Vec<NodeProject>,
    /// Connection incarnation; a newer epoch replaced an older one.
    #[serde(default)]
    pub epoch: u64,
    #[serde(default)]
    pub registered_at: String,
    #[serde(default)]
    pub last_seen_at: String,
    #[serde(default)]
    pub config: Option<NodeRuntime>,
}

/// The policy a node is running with, as it reported it on connect.
#[derive(Clone, Debug, Default, Deserialize)]
pub struct NodeRuntime {
    #[serde(default)]
    pub approval_mode: String,
    #[serde(default)]
    pub guard_allow: Vec<String>,
}

/// One model a node can run, as `nodes.models` answered.
#[derive(Clone, Debug, Deserialize)]
pub struct NodeModelInfo {
    pub provider: String,
    pub id: String,
    pub name: String,
    #[serde(default)]
    pub reasoning: bool,
    #[serde(default)]
    pub thinking_levels: Vec<String>,
    #[serde(default)]
    pub auth: NodeAuthInfo,
}

/// A provider's credential state. No secret ever reaches the client.
#[derive(Clone, Debug, Default, Deserialize)]
pub struct NodeAuthInfo {
    #[serde(default)]
    pub configured: bool,
    #[serde(default)]
    pub source: Option<String>,
}

/// One slash command the session's prompt accepts. Built-in terminal commands
/// are not here: Pi handles those in its editor, not through `prompt`.
#[derive(Clone, Debug, Deserialize, PartialEq, Eq)]
pub struct SlashCommand {
    pub name: String,
    #[serde(default)]
    pub description: String,
    #[serde(default)]
    pub source: Option<String>,
}

impl SlashCommand {
    /// The origin as a short word the menu can show beside the description.
    pub fn source_label(&self) -> Option<&'static str> {
        match self.source.as_deref() {
            Some("extension") => Some("拡張"),
            Some("prompt") => Some("テンプレート"),
            Some("skill") => Some("スキル"),
            Some("builtin") => Some("組み込み"),
            _ => None,
        }
    }
}

/// The Pi slash commands the client itself answers, because they operate the
/// editor or the session rather than the model. The node supplies the rest:
/// extension commands, prompt templates, and skills.
pub fn builtin_slash_commands() -> Vec<SlashCommand> {
    [
        ("model", "モデルを切り替える（引数なしで一覧）"),
        ("thinking", "思考レベルを設定する"),
        ("name", "セッション名を設定・表示する"),
        ("session", "現在のセッション情報を表示する"),
        ("new", "新しいセッションを開始する"),
        ("settings", "設定を開く"),
        ("copy", "最後の応答をコピーする"),
    ]
    .into_iter()
    .map(|(name, description)| SlashCommand {
        name: name.to_owned(),
        description: description.to_owned(),
        source: Some("builtin".to_owned()),
    })
    .collect()
}

/// Reads the `commands` field of a session response or stream update.
/// A shape the client cannot read is an error, not an empty list: an empty
/// list would read as "this session has no commands".
pub fn parse_slash_commands(value: &Value) -> Result<Vec<SlashCommand>, String> {
    let items = value
        .as_array()
        .ok_or_else(|| "commands is not an array".to_owned())?;
    let mut commands = Vec::with_capacity(items.len());
    for item in items {
        let name = item
            .get("name")
            .and_then(Value::as_str)
            .filter(|name| !name.trim().is_empty())
            .ok_or_else(|| "a slash command has no name".to_owned())?;
        commands.push(SlashCommand {
            name: name.to_owned(),
            description: item
                .get("description")
                .and_then(Value::as_str)
                .unwrap_or_default()
                .to_owned(),
            source: item
                .get("source")
                .and_then(Value::as_str)
                .map(str::to_owned),
        });
    }
    Ok(commands)
}

/// Where one node's model listing stands. Every view (chat picker, ops panel,
/// settings) reads the same entry, keyed by node id, so an answer can never
/// land in a slot nobody is reading.
#[allow(dead_code)]
#[derive(Clone, Debug)]
pub enum NodeModelsState {
    Loading,
    Loaded(NodeModels),
    Failed(String),
}

#[allow(dead_code)]
impl NodeModelsState {
    /// The one-line status every view shows while a listing is not usable:
    /// what is happening, or why nothing can be listed. The views arrange it
    /// (a picker line, a panel, a combobox) but do not restate it.
    pub fn status_line(&self) -> Option<String> {
        match self {
            NodeModelsState::Loading => Some("読み込み中…".to_owned()),
            NodeModelsState::Failed(error) => Some(format!("読めません: {error}")),
            NodeModelsState::Loaded(listing) if listing.models.is_empty() => {
                Some("使えるモデルがありません".to_owned())
            }
            NodeModelsState::Loaded(_) => None,
        }
    }

    /// The loaded listing, when there is one worth picking from.
    pub fn loaded(&self) -> Option<&NodeModels> {
        match self {
            NodeModelsState::Loaded(listing) if !listing.models.is_empty() => Some(listing),
            _ => None,
        }
    }

    /// Whether a model can be chosen at all: it exists and its provider has a
    /// credential. Every picker disables the same way.
    pub fn is_selectable(&self, model: &NodeModelInfo) -> bool {
        self.loaded().is_some_and(|listing| {
            listing
                .providers
                .iter()
                .any(|p| p.id == model.provider && p.auth.configured)
        })
    }

    /// The model a `provider/model-id` reference names, when the node listed
    /// it. A free-text setting is checked against this before it is saved.
    pub fn model_reference(&self, reference: &str) -> Option<&NodeModelInfo> {
        let (provider, id) = reference.split_once('/')?;
        self.loaded()?
            .models
            .iter()
            .find(|model| model.provider == provider && model.id == id)
    }

    /// Whether a `provider/model-id` reference can run now: listed and its
    /// provider has a credential.
    pub fn is_selectable_reference(&self, reference: &str) -> bool {
        self.model_reference(reference)
            .is_some_and(|model| self.is_selectable(model))
    }

    /// Whether a provider has a credential, even for models the chat listing
    /// does not carry (decision models).
    pub fn provider_configured(&self, provider: &str) -> bool {
        self.loaded().is_some_and(|listing| {
            listing
                .providers
                .iter()
                .any(|p| p.id == provider && p.auth.configured)
        })
    }
}

/// One node's `nodes.models` answer: the models it can run right now,
/// every provider it knows (configured or not), and its default selection.
#[derive(Clone, Debug, Deserialize)]
pub struct NodeModels {
    pub models: Vec<NodeModelInfo>,
    pub providers: Vec<NodeProviderInfo>,
    pub defaults: NodeDefaults,
}

impl NodeModels {
    /// The default as `provider/model-id`, when the settings name both.
    pub fn default_reference(&self) -> Option<String> {
        match (&self.defaults.provider, &self.defaults.model) {
            (Some(provider), Some(model)) => Some(format!("{provider}/{model}")),
            _ => None,
        }
    }
}

/// The agent settings' default model; each part is absent while unset.
#[derive(Clone, Debug, Deserialize)]
pub struct NodeDefaults {
    pub provider: Option<String>,
    pub model: Option<String>,
}

/// Reads the `nodes.models` answer. A malformed answer is an error, not
/// an empty list: an empty list would read as "nothing configured".
pub fn parse_nodes_models(result: &Value) -> Result<NodeModels, String> {
    serde_json::from_value(result.clone()).map_err(|e| format!("models: {e}"))
}

#[derive(Clone, Debug, Deserialize)]
pub struct NodeProviderInfo {
    pub id: String,
    pub name: String,
    pub auth: NodeAuthInfo,
    /// Login flows the provider offers: `api_key` and/or `oauth`.
    pub login_methods: Vec<String>,
}

impl NodeProviderInfo {
    pub fn accepts_api_key(&self) -> bool {
        self.login_methods.iter().any(|method| method == "api_key")
    }
}

/// `12.3M` style, for a line that has no room for seven digits.
pub fn short_tokens(tokens: u64) -> String {
    if tokens >= 1_000_000 {
        format!("{:.1}M", tokens as f64 / 1_000_000.0)
    } else if tokens >= 1_000 {
        format!("{:.0}k", tokens as f64 / 1_000.0)
    } else {
        tokens.to_string()
    }
}

/// Dollars with enough digits that a single turn is not `$0.00`: a turn
/// usually costs a fraction of a cent.
pub fn format_cost(usd: f64) -> String {
    if usd == 0.0 {
        "$0".to_owned()
    } else if usd < 0.01 {
        format!("${usd:.4}")
    } else {
        format!("${usd:.2}")
    }
}

/// Where Memory Runner's `memory/global` cursor stands, as far as the GUI knows.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum MemoryRunCursor {
    /// Not asked yet.
    Unknown,
    /// The Hub has no such cursor: the runner has never committed a range.
    NotCreated,
    At(u64),
    Failed(String),
}

/// Reads the `GET /api/cursors/memory%2Fglobal` answer.
///
/// 404 is the Hub's way of saying the cursor was never written, which is a
/// state, not a failure; anything else without `cursor.seq` is a failure the
/// cursor section has to say out loud.
pub fn parse_memory_cursor(status: u16, body: Result<Vec<u8>, String>) -> MemoryRunCursor {
    let body = match body {
        Ok(body) => body,
        Err(error) => return MemoryRunCursor::Failed(error),
    };
    if status == 404 {
        return MemoryRunCursor::NotCreated;
    }
    let value = match serde_json::from_slice::<Value>(&body) {
        Ok(value) => value,
        Err(error) => return MemoryRunCursor::Failed(format!("cursor: {error}")),
    };
    match value
        .get("cursor")
        .and_then(|cursor| cursor.get("seq"))
        .and_then(Value::as_u64)
    {
        Some(seq) if status == 200 => MemoryRunCursor::At(seq),
        _ => MemoryRunCursor::Failed(format!("HTTP {status}: カーソルを読めませんでした")),
    }
}

/// One Memory scope as the Hub reads it out of the Memory store.
#[derive(Clone, Debug, Default, Deserialize)]
pub struct MemoryScope {
    #[serde(default)]
    pub scope: String,
    #[serde(default)]
    pub revision: u64,
    #[serde(default)]
    pub updated_at: Option<String>,
    #[serde(default)]
    pub units: Vec<MemoryUnitRow>,
    #[serde(default)]
    pub tombstones: Vec<MemoryTombstone>,
    #[serde(default)]
    pub applied_patches: u64,
}

#[derive(Clone, Debug, Default, Deserialize)]
pub struct MemoryUnitRow {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub content: String,
    #[serde(default)]
    pub evidence_count: u64,
    #[serde(default)]
    pub sources: Vec<MemoryUnitSource>,
    #[serde(default)]
    pub superseded_by: Option<String>,
    #[serde(default)]
    pub unit_time: String,
}

#[derive(Clone, Debug, Default, Deserialize)]
pub struct MemoryUnitSource {
    #[serde(default)]
    pub event_id: String,
    #[serde(default)]
    pub session_id: Option<String>,
    #[serde(default)]
    pub actor: Option<String>,
    #[serde(default)]
    pub stated_at: String,
    #[serde(default)]
    pub quote: String,
}

#[derive(Clone, Debug, Default, Deserialize)]
pub struct MemoryTombstone {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub reason: String,
    #[serde(default)]
    pub retired_at: String,
}

/// One Memory Runner execution, as `GET /api/memory-runs` records it.
///
/// What the run changed is not copied here: it lives in the Memory scopes'
/// applied-patch history and is read per run from
/// `GET /api/memory-runs/<run_id>/changes`.
#[derive(Clone, Debug, Deserialize)]
pub struct MemoryRun {
    #[allow(dead_code)]
    pub seq: u64,
    pub run_id: String,
    pub status: String,
    pub from_seq: u64,
    pub to_seq: u64,
    pub from_event_id: String,
    pub from_session_id: String,
    pub to_event_id: String,
    pub event_count: u64,
    pub session_count: u64,
    pub started_at: String,
    pub finished_at: String,
    #[serde(default)]
    pub turn: Option<MemoryRunTurn>,
    #[serde(default)]
    pub error: Option<String>,
}

/// A Memory unit as a patch writes it.
#[derive(Clone, Debug, Default, Deserialize)]
pub struct MemoryPatchUnit {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub scope: String,
    #[serde(default)]
    pub content: String,
    #[serde(default)]
    pub sources: Vec<MemoryUnitSource>,
    #[serde(default)]
    pub supersedes: Vec<String>,
}

/// One Memory operation in an applied patch.
#[derive(Clone, Debug, Deserialize)]
#[serde(tag = "op", rename_all = "lowercase")]
pub enum MemoryRunOp {
    Put { unit: MemoryPatchUnit },
    Retire { id: String, reason: String },
}

/// One applied Memory patch that names the run that caused it.
#[derive(Clone, Debug, Deserialize)]
pub struct MemoryChange {
    #[serde(default)]
    pub scope: String,
    #[allow(dead_code)]
    #[serde(default)]
    pub patch_id: String,
    #[allow(dead_code)]
    #[serde(default)]
    pub applied_at: String,
    #[allow(dead_code)]
    #[serde(default)]
    pub run_id: String,
    #[serde(default)]
    pub ops: Vec<MemoryRunOp>,
}

/// Memory Runner's own model turn.
#[derive(Clone, Debug, Deserialize)]
pub struct MemoryRunTurn {
    pub model: String,
    pub total_tokens: u64,
    /// Calls per tool, in the order the record lists them.
    pub tools: serde_json::Map<String, Value>,
}

/// Reads `GET /api/memory-runs?limit=100`, which is newest first. One record
/// that does not parse fails the whole read with the run it was: a dropped row
/// would hide a contract break.
pub fn parse_memory_runs(body: &[u8]) -> Result<Vec<MemoryRun>, String> {
    let value: Value =
        serde_json::from_slice(body).map_err(|error| format!("Memory Runner: {error}"))?;
    let runs = value
        .get("runs")
        .and_then(Value::as_array)
        .ok_or_else(|| "Memory Runner: the answer has no runs".to_owned())?;
    runs.iter()
        .map(|run| {
            let run_id = run
                .get("run_id")
                .and_then(Value::as_str)
                .unwrap_or_default();
            serde_json::from_value::<MemoryRun>(run.clone())
                .map_err(|error| format!("Memory Runner run {run_id}: {error}"))
        })
        .collect()
}

/// Reads `GET /api/memory-runs/<run_id>/changes`: the applied Memory patches
/// that name the run. A patch that does not parse fails the whole read.
pub fn parse_memory_changes(body: &[u8]) -> Result<Vec<MemoryChange>, String> {
    let value: Value =
        serde_json::from_slice(body).map_err(|error| format!("Memory changes: {error}"))?;
    let changes = value
        .get("changes")
        .and_then(Value::as_array)
        .ok_or_else(|| "Memory changes: the answer has no changes".to_owned())?;
    changes
        .iter()
        .map(|change| {
            let patch_id = change
                .get("patch_id")
                .and_then(Value::as_str)
                .unwrap_or_default();
            serde_json::from_value::<MemoryChange>(change.clone())
                .map_err(|error| format!("Memory change {patch_id}: {error}"))
        })
        .collect()
}

/// `GET /api/hub`: which Hub this is and since when.
#[derive(Clone, Debug, Deserialize)]
pub struct HubInfo {
    pub version: String,
    pub started_at: String,
}

/// A guard verdict as the gate recorded it.
#[derive(Clone, Debug, Default)]
pub struct GuardInfo {
    pub event_id: String,
    pub mode: String,
    pub outcome: String,
    pub action: Option<String>,
    pub detail: String,
    pub tool_name: String,
    pub tool_call_id: Option<String>,
    pub command: Option<String>,
}

/// What one turn of the agent spent, summed from the recorded `turn_usage`.
/// `reasoning_tokens` is a subset of `output_tokens` (the shared contract
/// says providers that report the breakdown include it in output), so it is
/// carried for display but never added into the totals again.
#[derive(Clone, Debug, Default)]
pub struct UsageTotals {
    pub turns: u64,
    pub input_tokens: u64,
    pub output_tokens: u64,
    pub reasoning_tokens: Option<u64>,
    pub cache_read_tokens: u64,
    pub cache_write_tokens: u64,
    pub total_tokens: u64,
    pub cost_usd: f64,
    pub cost_from_provider: bool,
}

/// One recorded `turn_usage`: what a single turn spent.
#[derive(Clone, Debug, Default)]
pub struct TurnUsage {
    pub turn: u32,
    pub model: Option<String>,
    pub totals: UsageTotals,
}

/// A row of the transcript after folding: runs of plain tool calls collapse to
/// one row so the shape of a turn (what it read, where it went wrong) stays
/// visible instead of being buried under identical lines.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum SessionRow {
    /// The transcript item at this index (live items follow the recorded ones).
    Item(usize),
    /// `count` consecutive folded items starting at item `first`.
    Fold { first: usize, count: usize },
}

impl SessionData {
    /// The transcript as rows. `fold_from` is the run length that folds; a run
    /// shorter than that is shown item by item. An expanded fold stays expanded
    /// until it is collapsed again, so pressing it does not fight the rebuild.
    pub fn rows(&self, fold_from: usize) -> Vec<SessionRow> {
        let mut rows = Vec::with_capacity(self.items.len() + self.live_len());
        let mut index = 0;
        while index < self.items.len() {
            let item = &self.items[index];
            let foldable = matches!(
                item.kind,
                ItemKind::Tool {
                    is_error: false,
                    ..
                }
            );
            if !foldable {
                rows.push(SessionRow::Item(index));
                index += 1;
                continue;
            }
            let mut end = index;
            while end < self.items.len()
                && matches!(
                    self.items[end].kind,
                    ItemKind::Tool {
                        is_error: false,
                        ..
                    }
                )
            {
                end += 1;
            }
            let run = end - index;
            let key = Self::fold_key(&self.items[index].id);
            if run >= fold_from && !self.expanded_tools.contains(&key) {
                // Keep what the turn started with and where it ended up; fold
                // what lies between, the way the design draws "ほか 12 件".
                rows.push(SessionRow::Item(index));
                rows.push(SessionRow::Item(index + 1));
                if run > 3 {
                    rows.push(SessionRow::Fold {
                        first: index + 2,
                        count: run - 3,
                    });
                }
                rows.push(SessionRow::Item(end - 1));
            } else {
                rows.extend((index..end).map(SessionRow::Item));
            }
            index = end;
        }
        let recorded = self.items.len();
        rows.extend((0..self.live_len()).map(|offset| SessionRow::Item(recorded + offset)));
        rows
    }

    /// The guard verdict about one tool call, when the gate recorded one. A call
    /// is identified by its call id; the event id is the fallback for records
    /// written before the id was carried.
    pub fn guard_for(&self, tool_call_id: &str, event_id: Option<&str>) -> Option<GuardInfo> {
        self.items.iter().find_map(|item| match &item.kind {
            ItemKind::Guard { info }
                if info.tool_call_id.as_deref() == Some(tool_call_id)
                    || (event_id.is_some() && item.event_id.as_deref() == event_id) =>
            {
                Some(info.clone())
            }
            _ => None,
        })
    }

    pub fn fold_key(first_item_id: &str) -> String {
        format!("fold:{first_item_id}")
    }

    pub fn toggle_fold(&mut self, first_item_id: String) {
        let key = Self::fold_key(&first_item_id);
        if !self.expanded_tools.remove(&key) {
            self.expanded_tools.insert(key);
        }
        self.structure_version = self.structure_version.wrapping_add(1);
    }
}

/// The numbers a screen shows about a session, counted once per frame.
#[derive(Clone, Debug, Default)]
pub struct SessionStats {
    pub usage: UsageTotals,
    pub steps: u64,
    pub tool_errors: u64,
    pub monitor_notes: u64,
    pub guard_blocks: u64,
    pub steers: u64,
    pub compactions: u64,
}

impl UsageTotals {
    pub fn add(&mut self, other: &UsageTotals) {
        self.turns += other.turns;
        self.input_tokens += other.input_tokens;
        self.output_tokens += other.output_tokens;
        self.reasoning_tokens = match (self.reasoning_tokens, other.reasoning_tokens) {
            (None, None) => None,
            (left, right) => Some(left.unwrap_or(0) + right.unwrap_or(0)),
        };
        self.cache_read_tokens += other.cache_read_tokens;
        self.cache_write_tokens += other.cache_write_tokens;
        self.total_tokens += other.total_tokens;
        self.cost_usd += other.cost_usd;
        self.cost_from_provider = self.cost_from_provider || other.cost_from_provider;
    }

    /// `12.3M` style, for a line that has no room for seven digits.
    pub fn short_tokens(&self) -> String {
        short_tokens(self.total_tokens)
    }

    pub fn cost(&self) -> String {
        format_cost(self.cost_usd)
    }

    /// The share of input tokens served from the prompt cache.
    pub fn cache_share(&self) -> u8 {
        let input = self.input_tokens + self.cache_read_tokens;
        if input == 0 {
            return 0;
        }
        ((self.cache_read_tokens as f64 / input as f64) * 100.0).round() as u8
    }
}

#[allow(dead_code)]
#[derive(Clone, Debug, Default, Deserialize)]
pub struct SessionSummary {
    #[serde(default)]
    pub session_id: String,
    #[serde(default)]
    pub parent_session_id: Option<String>,
    #[serde(default)]
    pub project_id: Option<String>,
    #[serde(default)]
    pub node_id: String,
    #[serde(default = "idle")]
    pub status: String,
    #[serde(default)]
    pub updated_at: String,
    #[serde(default)]
    pub cwd: Option<String>,
    #[serde(default)]
    pub title: Option<String>,
}

impl SessionSummary {
    pub fn awaiting_approval(&self) -> bool {
        self.status == "awaiting_approval"
    }
}

/// The one-line name of a session as the Hub holds it. The Hub owns the title;
/// until it has one, the working directory's name and then the id stand in.
pub fn summary_title(summary: &SessionSummary) -> String {
    summary
        .title
        .as_deref()
        .map(str::trim)
        .filter(|title| !title.is_empty())
        .map(str::to_owned)
        .or_else(|| summary.cwd.as_deref().and_then(cwd_basename))
        .unwrap_or_else(|| short_id(&summary.session_id))
}

fn idle() -> String {
    "idle".to_owned()
}

/// One row of the inbox. The sidebar is a virtualised list over these, so the
/// whole list must exist while only the visible rows are built.
#[derive(Clone, Debug)]
pub enum InboxRow {
    /// A section's header, with its count where the design shows one.
    Section {
        title: &'static str,
        count: Option<usize>,
    },
    /// A project inside 最近. A collapsed project shows its count instead of
    /// its sessions.
    Project {
        name: String,
        project_id: Option<String>,
        count: usize,
        collapsed: bool,
    },
    /// A session by index into the session list; `sub` rows sit under a
    /// project and are indented.
    Session { index: usize, sub: bool },
}

/// Inbox order is the order the person's attention moves in: what waits, what
/// runs now, then everything else by its project, newest group first. A
/// section's count is shown only where the design shows one (最近 has none),
/// and a collapsed project shows how many sessions it hides.
pub fn build_inbox(
    sessions: &[SessionSummary],
    data: &HashMap<String, SessionData>,
    query: &str,
    collapsed_projects: &std::collections::HashSet<String>,
    project_name: &dyn Fn(&str) -> Option<String>,
) -> Vec<InboxRow> {
    let query = query.to_lowercase();
    let title = |session: &SessionSummary| -> String {
        data.get(&session.session_id)
            .map(|d| d.display_title())
            .unwrap_or_else(|| summary_title(session))
    };
    let mut waiting: Vec<usize> = Vec::new();
    let mut running: Vec<usize> = Vec::new();
    let mut recent: Vec<usize> = Vec::new();
    for (index, session) in sessions.iter().enumerate() {
        if !query.is_empty() && !title(session).to_lowercase().contains(&query) {
            continue;
        }
        let (status, awaiting) = data
            .get(&session.session_id)
            .map(|d| (d.summary.status.clone(), d.awaiting_approval()))
            .unwrap_or_else(|| (session.status.clone(), session.awaiting_approval()));
        if awaiting || status == "awaiting_approval" {
            waiting.push(index);
        } else if status == "active" {
            running.push(index);
        } else {
            recent.push(index);
        }
    }
    let by_recent = |indices: &mut Vec<usize>| {
        indices.sort_by(|left, right| sessions[*right].updated_at.cmp(&sessions[*left].updated_at));
    };
    by_recent(&mut waiting);
    by_recent(&mut running);

    let mut rows = Vec::with_capacity(recent.len() + 12);
    if !waiting.is_empty() {
        rows.push(InboxRow::Section {
            title: "要対応",
            count: Some(waiting.len()),
        });
        rows.extend(waiting.iter().map(|index| InboxRow::Session {
            index: *index,
            sub: false,
        }));
    }
    if !running.is_empty() {
        rows.push(InboxRow::Section {
            title: "実行中",
            count: Some(running.len()),
        });
        rows.extend(running.iter().map(|index| InboxRow::Session {
            index: *index,
            sub: false,
        }));
    }

    // 最近 groups by project, newest group first, so a workspace reads as one
    // block instead of interleaving with the others.
    let mut groups: Vec<(String, Option<String>, Vec<usize>)> = Vec::new();
    let mut order = recent;
    by_recent(&mut order);
    for index in order {
        let project_id = sessions[index].project_id.clone();
        let name = project_id
            .as_deref()
            .and_then(project_name)
            .unwrap_or_else(|| "global".to_owned());
        match groups.iter_mut().find(|(existing, _, _)| *existing == name) {
            Some((_, _, members)) => members.push(index),
            None => groups.push((name, project_id, vec![index])),
        }
    }
    if !groups.is_empty() {
        rows.push(InboxRow::Section {
            title: "最近",
            count: None,
        });
        for (name, project_id, members) in groups {
            let collapsed = collapsed_projects.contains(&name);
            rows.push(InboxRow::Project {
                name: name.clone(),
                project_id,
                count: members.len(),
                collapsed,
            });
            if collapsed {
                continue;
            }
            rows.extend(
                members
                    .into_iter()
                    .map(|index| InboxRow::Session { index, sub: true }),
            );
        }
    }
    rows
}

#[allow(dead_code)]
#[derive(Clone, Debug, Default, Deserialize)]
pub struct Project {
    #[serde(default)]
    pub project_id: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub aliases: Vec<String>,
    #[serde(default)]
    pub created_at: String,
}

/// One Session Monitor note, recorded as `session_monitor_note`. The content
/// is the steering text the monitor delivered into the running session; the
/// note names the Memory units it used but carries no evidence array of its
/// own — provenance belongs to Memory.
#[derive(Clone, Debug, Default)]
pub struct MonitorNote {
    pub phase: String,
    pub model_type: String,
    pub model: String,
    pub content: String,
    pub unit_ids: Vec<String>,
    pub target_event_id: Option<String>,
    pub duration_ms: u64,
    pub confidence: Option<f64>,
}

impl MonitorNote {
    pub fn phase_label(&self) -> String {
        match self.phase.as_str() {
            "initial" => "初期".to_owned(),
            "periodic" => "定期".to_owned(),
            other => other.to_owned(),
        }
    }

    pub fn model_type_label(&self) -> String {
        match self.model_type.as_str() {
            "llm" => "LLM".to_owned(),
            "decision" => "判断モデル".to_owned(),
            other => other.to_owned(),
        }
    }

    pub fn duration_text(&self) -> String {
        if self.duration_ms < 1000 {
            format!("{}ms", self.duration_ms)
        } else {
            format!("{:.1}s", self.duration_ms as f64 / 1000.0)
        }
    }
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ToolStatus {
    Running,
    Completed,
    Failed,
}

impl ToolStatus {
    pub fn label(self) -> &'static str {
        match self {
            ToolStatus::Running => "running",
            ToolStatus::Completed => "done",
            ToolStatus::Failed => "failed",
        }
    }
}

#[allow(dead_code)]
#[derive(Clone, Debug)]
pub enum ItemKind {
    User {
        text: String,
        steer: bool,
        pending: bool,
    },
    AssistantText {
        text: String,
        streaming: bool,
    },
    Thinking {
        text: String,
        redacted: bool,
    },
    Tool {
        tool_call_id: String,
        name: String,
        args: Value,
        status: ToolStatus,
        output: String,
        is_error: bool,
    },
    MonitorNote {
        info: MonitorNote,
    },
    Guard {
        info: GuardInfo,
    },
    System {
        kind: String,
        text: String,
    },
    Error {
        text: String,
    },
}

#[derive(Clone, Debug)]
pub struct TimelineItem {
    pub id: String,
    pub event_id: Option<String>,
    #[allow(dead_code)]
    pub ts: String,
    /// Which turn of the conversation the item belongs to, counting the user
    /// messages: the first user message opens turn 1. Items recorded before any
    /// user message (session meta, the memory core) belong to turn 0.
    pub turn: u32,
    pub kind: ItemKind,
}

#[derive(Clone, Debug, Default)]
pub struct LiveState {
    pub text: String,
    pub thinking: String,
    pub tools: Vec<TimelineItem>,
}

impl LiveState {
    pub fn is_empty(&self) -> bool {
        self.text.is_empty() && self.thinking.is_empty() && self.tools.is_empty()
    }

    pub fn len(&self) -> usize {
        usize::from(!self.thinking.is_empty())
            + usize::from(!self.text.is_empty())
            + self.tools.len()
    }

    pub fn item(&self, index: usize) -> Option<TimelineItem> {
        let mut at = index;
        if !self.thinking.is_empty() {
            if at == 0 {
                return Some(TimelineItem {
                    id: "live:thinking".to_owned(),
                    event_id: None,
                    ts: String::new(),
                    turn: 0,
                    kind: ItemKind::Thinking {
                        text: self.thinking.clone(),
                        redacted: false,
                    },
                });
            }
            at -= 1;
        }
        if !self.text.is_empty() {
            if at == 0 {
                return Some(TimelineItem {
                    id: "live:text".to_owned(),
                    event_id: None,
                    ts: String::new(),
                    turn: 0,
                    kind: ItemKind::AssistantText {
                        text: self.text.clone(),
                        streaming: true,
                    },
                });
            }
            at -= 1;
        }
        self.tools.get(at).cloned()
    }

    pub fn clear_text(&mut self) {
        self.text.clear();
        self.thinking.clear();
    }

    pub fn clear(&mut self) {
        self.clear_text();
        self.tools.clear();
    }
}

#[derive(Clone, Debug)]
pub struct SessionData {
    pub summary: SessionSummary,
    pub items: Vec<TimelineItem>,
    pub event_ids: HashSet<String>,
    pub last_event_id: Option<String>,
    pub loaded: bool,
    pub loading: bool,
    pub subscribed: bool,
    pub subscribing: bool,
    pub running: bool,
    pub closed: bool,
    pub pending_permissions: Vec<PendingPermission>,
    pub cwd: Option<String>,
    pub error: Option<String>,
    pub load_token: u64,
    pub structure_version: u64,
    pub live: LiveState,
    pub expanded_thinking: HashSet<String>,
    pub expanded_tools: HashSet<String>,
    pub pending_prompt: Option<u64>,
    pub pending_steer: Option<u64>,
    /// The turn the session is in now; a user message opens the next one.
    pub turn: u32,
    /// Summed `turn_usage` records, kept as they arrive.
    pub usage: UsageTotals,
    /// The same totals per turn, indexed by turn number (index 0 unused).
    pub turn_usage: Vec<UsageTotals>,
    /// The model the last recorded turn ran on.
    pub model: Option<String>,
    /// The slash commands the session's prompt accepts, and whether the node
    /// has said yet (an older node never does).
    pub commands: Vec<SlashCommand>,
    pub commands_loaded: bool,
    /// Each tool call's result entry, by tool call id: when it was recorded and
    /// which event it was (judgments about the step name that event).
    tool_finished: HashMap<String, ToolResultRef>,
    /// The inspector's view of each recorded event, by event id.
    raw: HashMap<String, RawEvent>,
}

/// What the trajectory's inspector shows of the event behind a row: where it
/// came from, and the record itself as the drawing's 生イベント block does.
/// The whole record is kept: the inspector opens it short and expands it on
/// request, and a record that cannot be read in full is no record.
#[derive(Clone, Debug)]
pub struct RawEvent {
    pub node_id: String,
    pub json: String,
}

impl RawEvent {
    fn of(event: &CanonicalEvent) -> RawEvent {
        // In the drawing's order — what, who, the record, where — which a
        // sorted map would lose.
        let payload = event.payload.clone();
        let indent = |json: String| json.replace('\n', "\n  ");
        let pretty = format!(
            "{{\n  \"kind\": {},\n  \"actor\": {},\n  \"payload\": {},\n  \"meta\": {}\n}}",
            Value::from(event.kind.as_str()),
            Value::from(event.actor.as_str()),
            indent(serde_json::to_string_pretty(&payload).unwrap_or_default()),
            serde_json::json!({
                "node_id": event.meta.node_id,
                "host_os": event.meta.host_os,
                "project_id": event.meta.project_id,
                "git_head": event.meta.git_head,
            }),
        );
        RawEvent {
            node_id: event.meta.node_id.clone(),
            json: pretty,
        }
    }
}

/// Where a tool call's result was recorded.
#[derive(Clone, Debug)]
struct ToolResultRef {
    ts: String,
    event_id: String,
}

impl SessionData {
    /// The one "is this turn running" predicate: the live flag, or the last
    /// summary said active. Views and the app state read this instead of
    /// restating the disjunction.
    pub fn is_running(&self) -> bool {
        self.running || self.summary.status == "active"
    }

    pub fn awaiting_approval(&self) -> bool {
        !self.pending_permissions.is_empty() || self.summary.status == "awaiting_approval"
    }

    pub fn from_summary(summary: SessionSummary) -> SessionData {
        let running = summary.status == "active";
        SessionData {
            cwd: summary.cwd.clone(),
            summary,
            items: Vec::new(),
            event_ids: HashSet::new(),
            last_event_id: None,
            loaded: false,
            loading: false,
            subscribed: false,
            subscribing: false,
            running,
            closed: false,
            pending_permissions: Vec::new(),
            error: None,
            load_token: 0,
            structure_version: 0,
            live: LiveState::default(),
            expanded_thinking: HashSet::new(),
            expanded_tools: HashSet::new(),
            pending_prompt: None,
            pending_steer: None,
            turn: 0,
            usage: UsageTotals::default(),
            turn_usage: Vec::new(),
            model: None,
            commands: Vec::new(),
            commands_loaded: false,
            tool_finished: HashMap::new(),
            raw: HashMap::new(),
        }
    }

    pub fn apply_commands(&mut self, value: Option<&Value>) {
        let Some(value) = value else {
            return;
        };
        if let Ok(commands) = parse_slash_commands(value) {
            self.commands = commands;
            self.commands_loaded = true;
        }
    }

    /// The model selection comes from the config options the node reports.
    pub fn apply_config_options(&mut self, value: Option<&Value>) {
        let Some(options) = value.and_then(Value::as_array) else {
            return;
        };
        if let Some(current) = options
            .iter()
            .find(|option| option.get("id").and_then(Value::as_str) == Some("model"))
            .and_then(|option| option.get("current_value"))
            .and_then(Value::as_str)
            .filter(|current| !current.is_empty())
        {
            self.model = Some(current.to_owned());
        }
    }

    pub fn apply_summary(&mut self, summary: SessionSummary) {
        self.closed = false;
        if self.cwd.is_none() {
            self.cwd = summary.cwd.clone();
        }
        if summary.status == "active" {
            self.running = true;
        } else if self.pending_prompt.is_none() {
            self.running = false;
        }
        self.summary = summary;
        if !self.pending_permissions.is_empty() {
            self.summary.status = "awaiting_approval".to_owned();
        } else if self.pending_prompt.is_some() || self.pending_steer.is_some() {
            self.summary.status = "active".to_owned();
        }
    }

    /// The session's name as every screen shows it: the Hub's title, or the
    /// working directory's name and then the id while the Hub has none.
    pub fn display_title(&self) -> String {
        self.summary
            .title
            .as_deref()
            .map(str::trim)
            .filter(|title| !title.is_empty())
            .map(str::to_owned)
            .or_else(|| self.cwd.as_deref().and_then(cwd_basename))
            .unwrap_or_else(|| short_id(&self.summary.session_id))
    }

    pub fn live_len(&self) -> usize {
        self.live.len()
    }

    /// A user message opens the next turn. Steers join the turn they interrupt.
    fn begin_turn(&mut self) {
        self.turn = self.turn.saturating_add(1);
    }

    fn record_usage(&mut self, usage: TurnUsage) {
        self.usage.add(&usage.totals);
        if usage.model.is_some() {
            self.model = usage.model;
        }
        let index = usage.turn as usize;
        if self.turn_usage.len() <= index {
            self.turn_usage.resize(index + 1, UsageTotals::default());
        }
        self.turn_usage[index].add(&usage.totals);
    }

    pub fn turn_totals(&self, turn: u32) -> UsageTotals {
        self.turn_usage
            .get(turn as usize)
            .cloned()
            .unwrap_or_default()
    }

    /// The counts the chat status line and the trajectory header show. One pass
    /// over the transcript, so it stays honest while the session streams.
    pub fn stats(&self) -> SessionStats {
        let mut stats = SessionStats {
            usage: self.usage.clone(),
            ..Default::default()
        };
        for item in &self.items {
            match &item.kind {
                ItemKind::Tool { is_error, .. } => {
                    stats.steps += 1;
                    if *is_error {
                        stats.tool_errors += 1;
                    }
                }
                ItemKind::MonitorNote { .. } => {
                    stats.monitor_notes += 1;
                }
                ItemKind::Guard { info } => {
                    if info.outcome == "block" {
                        stats.guard_blocks += 1;
                    }
                }
                ItemKind::User { steer: true, .. } => stats.steers += 1,
                ItemKind::System { kind, .. } if kind == "compaction" => {
                    stats.compactions += 1;
                }
                _ => {}
            }
        }
        stats
    }

    pub fn render_item(&self, index: usize) -> Option<TimelineItem> {
        if index < self.items.len() {
            return self.items.get(index).cloned();
        }
        // Live items arrive before the entry that will record them; they belong
        // to whichever turn the session is in now.
        let mut item = self.live.item(index - self.items.len())?;
        item.turn = self.turn;
        Some(item)
    }

    pub fn render_key(&self, index: usize) -> String {
        self.render_item(index)
            .map(|item| item.id)
            .unwrap_or_else(|| format!("missing:{index}"))
    }

    pub fn apply_event(&mut self, event: &CanonicalEvent) {
        if !self.event_ids.insert(event.event_id.clone()) {
            return;
        }
        self.last_event_id = Some(event.event_id.clone());
        self.raw.insert(event.event_id.clone(), RawEvent::of(event));
        match event.kind.as_str() {
            "session_meta" => {
                if let Some(cwd) = event.payload.get("cwd").and_then(Value::as_str) {
                    self.cwd = Some(cwd.to_owned());
                }
                if self.model.is_none()
                    && let Some(model) = event
                        .payload
                        .get("model")
                        .and_then(Value::as_str)
                        .filter(|model| !model.is_empty())
                {
                    self.model = Some(model.to_owned());
                }
                self.closed = false;
            }
            "user_message" => {
                let text = event
                    .payload
                    .get("text")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                // A message sent while the turn was running is recorded as an
                // ordinary user message; the optimistic bubble already knows it
                // was a steer. A monitor-delivered steer is a steer too.
                let steer = if let Some(position) = self.items.iter().rposition(|item| {
                    matches!(
                        &item.kind,
                        ItemKind::User { pending: true, text: pending, .. }
                            if pending.trim() == text.trim()
                    )
                }) {
                    match self.items.remove(position).kind {
                        ItemKind::User { steer, .. } => steer,
                        _ => false,
                    }
                } else {
                    event.actor == "monitor"
                };
                if !steer {
                    self.begin_turn();
                }
                self.push(
                    event,
                    "user",
                    ItemKind::User {
                        text,
                        steer,
                        pending: false,
                    },
                );
            }
            "thought" => {
                let text = event
                    .payload
                    .get("text")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                self.live.thinking.clear();
                if !text.is_empty() {
                    self.push(
                        event,
                        "thinking",
                        ItemKind::Thinking {
                            text,
                            redacted: false,
                        },
                    );
                }
            }
            "assistant_message" => {
                let text = event
                    .payload
                    .get("text")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                self.live.text.clear();
                if !text.is_empty() {
                    self.push(
                        event,
                        "assistant",
                        ItemKind::AssistantText {
                            text,
                            streaming: false,
                        },
                    );
                }
            }
            "tool_call" => {
                let tool_call_id = event
                    .payload
                    .get("tool_call_id")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                let name = event
                    .payload
                    .get("name")
                    .and_then(Value::as_str)
                    .unwrap_or("tool")
                    .to_owned();
                let args = event.payload.get("input").cloned().unwrap_or(Value::Null);
                self.live.tools.retain(|item| {
                    !matches!(&item.kind, ItemKind::Tool { tool_call_id: id, .. } if id == &tool_call_id)
                });
                self.push(
                    event,
                    &format!("tool:{tool_call_id}"),
                    ItemKind::Tool {
                        tool_call_id,
                        name,
                        args,
                        status: ToolStatus::Running,
                        output: String::new(),
                        is_error: false,
                    },
                );
            }
            "tool_result" => {
                let tool_call_id = event
                    .payload
                    .get("tool_call_id")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                let name = event
                    .payload
                    .get("name")
                    .and_then(Value::as_str)
                    .unwrap_or("tool")
                    .to_owned();
                // `ToolResultPayload`: the output is `text`, and a call that did
                // not complete says so in `status`.
                let output = event
                    .payload
                    .get("text")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                let is_error = matches!(
                    event.payload.get("status").and_then(Value::as_str),
                    Some("failed" | "cancelled")
                );
                let status = if is_error {
                    ToolStatus::Failed
                } else {
                    ToolStatus::Completed
                };
                self.tool_finished.insert(
                    tool_call_id.clone(),
                    ToolResultRef {
                        ts: event.ts.clone(),
                        event_id: event.event_id.clone(),
                    },
                );
                self.live.tools.retain(|item| {
                    !matches!(&item.kind, ItemKind::Tool { tool_call_id: id, .. } if id == &tool_call_id)
                });
                if let Some(existing) = self.items.iter_mut().rev().find(|item| {
                    matches!(&item.kind, ItemKind::Tool { tool_call_id: id, .. } if id == &tool_call_id)
                }) {
                    if let ItemKind::Tool {
                        status: old_status,
                        output: old_output,
                        is_error: old_error,
                        ..
                    } = &mut existing.kind
                    {
                        *old_status = status;
                        *old_output = output;
                        *old_error = is_error;
                    }
                    self.structure_version = self.structure_version.wrapping_add(1);
                } else {
                    self.push(
                        event,
                        &format!("tool-result:{tool_call_id}"),
                        ItemKind::Tool {
                            tool_call_id,
                            name,
                            args: Value::Null,
                            status,
                            output,
                            is_error,
                        },
                    );
                }
            }
            "permission" => {
                let request_id = event
                    .payload
                    .get("request_id")
                    .and_then(Value::as_str)
                    .unwrap_or_default();
                self.clear_permission(request_id);
                // `PermissionPayload`: who decided (`gate` or `user`) and what
                // (`allow`, `reject`, `cancelled`). A rejection is a block.
                let decision = event
                    .payload
                    .get("decision")
                    .and_then(Value::as_str)
                    .unwrap_or("unknown");
                let info = GuardInfo {
                    event_id: event.event_id.clone(),
                    mode: event
                        .payload
                        .get("decided_by")
                        .and_then(Value::as_str)
                        .unwrap_or("gate")
                        .to_owned(),
                    outcome: match decision {
                        "reject" => "block",
                        other => other,
                    }
                    .to_owned(),
                    action: None,
                    detail: event
                        .payload
                        .get("reason")
                        .and_then(Value::as_str)
                        .or_else(|| event.payload.get("title").and_then(Value::as_str))
                        .unwrap_or_default()
                        .to_owned(),
                    tool_name: event
                        .payload
                        .get("tool_name")
                        .and_then(Value::as_str)
                        .unwrap_or("tool")
                        .to_owned(),
                    // `PermissionPayload` names the request, not the call; the
                    // call it gated is the latest one that ran the same command.
                    tool_call_id: event
                        .payload
                        .get("command")
                        .and_then(Value::as_str)
                        .and_then(|command| {
                            self.items.iter().rev().find_map(|item| match &item.kind {
                                ItemKind::Tool {
                                    tool_call_id, args, ..
                                } if args.get("command").and_then(Value::as_str)
                                    == Some(command) =>
                                {
                                    Some(tool_call_id.clone())
                                }
                                _ => None,
                            })
                        }),
                    command: event
                        .payload
                        .get("command")
                        .and_then(Value::as_str)
                        .map(str::to_owned),
                };
                self.push(event, "permission", ItemKind::Guard { info });
            }
            "session_monitor_note" => {
                let info = MonitorNote {
                    phase: event
                        .payload
                        .get("phase")
                        .and_then(Value::as_str)
                        .unwrap_or_default()
                        .to_owned(),
                    model_type: event
                        .payload
                        .get("model_type")
                        .and_then(Value::as_str)
                        .unwrap_or_default()
                        .to_owned(),
                    model: event
                        .payload
                        .get("model")
                        .and_then(Value::as_str)
                        .unwrap_or_default()
                        .to_owned(),
                    content: event
                        .payload
                        .get("content")
                        .and_then(Value::as_str)
                        .unwrap_or_default()
                        .to_owned(),
                    unit_ids: parse_string_array(event.payload.get("unit_ids")),
                    target_event_id: event
                        .payload
                        .get("target_event_id")
                        .and_then(Value::as_str)
                        .map(str::to_owned),
                    duration_ms: event
                        .payload
                        .get("duration_ms")
                        .and_then(Value::as_u64)
                        .unwrap_or(0),
                    confidence: event.payload.get("confidence").and_then(Value::as_f64),
                };
                self.push(event, "monitor", ItemKind::MonitorNote { info });
            }
            "turn_usage" => {
                if let Some(usage) = parse_turn_usage(&event.payload) {
                    self.record_usage(usage);
                    self.structure_version = self.structure_version.wrapping_add(1);
                }
            }
            "compaction" => {
                let summary = event
                    .payload
                    .get("summary")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                self.push(
                    event,
                    "compaction",
                    ItemKind::System {
                        kind: "compaction".to_owned(),
                        text: summary,
                    },
                );
            }
            other => {
                self.push(
                    event,
                    "unknown",
                    ItemKind::System {
                        kind: other.to_owned(),
                        text: format!("未対応のイベント種別: {other}"),
                    },
                );
            }
        }
    }

    /// How long the tool call at `index` took. Pi runs one message's calls in
    /// turn, so a call starts when the previous call of the same message
    /// finished (the first one when the message was recorded) and ends when
    /// its result was. `None` while it runs.
    pub fn tool_duration(&self, index: usize) -> Option<f64> {
        let (started, finished) = self.tool_span(index)?;
        let seconds = (finished - started).num_milliseconds() as f64 / 1000.0;
        (seconds >= 0.0).then_some(seconds)
    }

    /// The inspector's view of a recorded event.
    pub fn raw_event(&self, event_id: &str) -> Option<&RawEvent> {
        self.raw.get(event_id)
    }

    /// The event that carried a tool call's result: what judgments about the
    /// step name when the call and its result are two entries.
    pub fn tool_result_event(&self, tool_call_id: &str) -> Option<&str> {
        self.tool_finished
            .get(tool_call_id)
            .map(|result| result.event_id.as_str())
    }

    /// Where each recorded item falls on the session's working clock: seconds
    /// since it began, counting only the time its turns ran. The wait between
    /// one turn's last record and the next turn's first is the person's, not
    /// the work's, so it is left out: a session picked up again a day later
    /// reads as one stretch of work.
    pub fn working_clock(&self) -> Vec<f64> {
        let mut out = Vec::with_capacity(self.items.len());
        let mut elapsed = 0.0f64;
        let mut last: Option<(u32, chrono::DateTime<chrono::FixedOffset>)> = None;
        for item in &self.items {
            if let Ok(at) = chrono::DateTime::parse_from_rfc3339(&item.ts) {
                if let Some((turn, previous)) = last
                    && turn == item.turn
                {
                    elapsed += ((at - previous).num_milliseconds() as f64 / 1000.0).max(0.0);
                }
                last = Some((item.turn, at));
            }
            out.push(elapsed);
        }
        out
    }

    /// How long the calls `first..first + count` took together.
    pub fn tools_duration(&self, first: usize, count: usize) -> Option<f64> {
        let (started, _) = self.tool_span(first)?;
        let (_, finished) = self.tool_span(first + count - 1)?;
        let seconds = (finished - started).num_milliseconds() as f64 / 1000.0;
        (seconds >= 0.0).then_some(seconds)
    }

    fn tool_span(
        &self,
        index: usize,
    ) -> Option<(
        chrono::DateTime<chrono::FixedOffset>,
        chrono::DateTime<chrono::FixedOffset>,
    )> {
        let parse = |ts: &str| chrono::DateTime::parse_from_rfc3339(ts).ok();
        let finished_of = |item: &TimelineItem| match &item.kind {
            ItemKind::Tool { tool_call_id, .. } => self
                .tool_finished
                .get(tool_call_id)
                .and_then(|result| parse(&result.ts)),
            _ => None,
        };
        let item = self.items.get(index)?;
        let finished = finished_of(item)?;
        let previous = index
            .checked_sub(1)
            .and_then(|before| self.items.get(before))
            .filter(|before| before.event_id == item.event_id)
            .and_then(finished_of);
        let started = match previous {
            Some(previous) => previous,
            None => parse(&item.ts)?,
        };
        Some((started, finished))
    }

    fn push(&mut self, event: &CanonicalEvent, suffix: &str, kind: ItemKind) {
        let id = format!("{}:{suffix}", event.event_id);
        if self.items.iter().any(|item| item.id == id) {
            return;
        }
        self.items.push(TimelineItem {
            id: id.clone(),
            event_id: Some(event.event_id.clone()),
            ts: event.ts.clone(),
            turn: self.turn,
            kind,
        });
        self.structure_version = self.structure_version.wrapping_add(1);
    }

    /// The transient live overlay from `session.stream`, in its current shape:
    /// `text`/`thought` carry one delta chunk each; `tool_start` names the call;
    /// `tool_update` reports how it ended; `commands` and `config` replace the
    /// menu list and the model selection.
    pub fn apply_stream(&mut self, params: &Value) {
        let Some(kind) = params.get("kind").and_then(Value::as_str) else {
            return;
        };
        match kind {
            "text" => {
                if let Some(text) = params.get("text").and_then(Value::as_str) {
                    self.live.text.push_str(text);
                    self.running = true;
                }
            }
            "thought" => {
                if let Some(text) = params.get("text").and_then(Value::as_str) {
                    self.live.thinking.push_str(text);
                    self.running = true;
                }
            }
            "commands" => self.apply_commands(params.get("commands")),
            "config" => self.apply_config_options(params.get("config_options")),
            "tool_start" => {
                let id = params
                    .get("tool_call_id")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                let name = params
                    .get("tool_name")
                    .and_then(Value::as_str)
                    .unwrap_or("tool")
                    .to_owned();
                self.upsert_live_tool(
                    id,
                    name,
                    Value::Null,
                    ToolStatus::Running,
                    String::new(),
                    false,
                );
                self.running = true;
            }
            "tool_update" => {
                let id = params
                    .get("tool_call_id")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                let status = match params.get("tool_status").and_then(Value::as_str) {
                    Some("completed") => ToolStatus::Completed,
                    Some("failed") | Some("cancelled") => ToolStatus::Failed,
                    _ => return,
                };
                let is_error = status == ToolStatus::Failed;
                if let Some(item) = self.live.tools.iter_mut().find(|item| match &item.kind {
                    ItemKind::Tool { tool_call_id, .. } => tool_call_id == &id,
                    _ => false,
                }) && let ItemKind::Tool {
                    status: old,
                    is_error: old_error,
                    ..
                } = &mut item.kind
                {
                    *old = status;
                    *old_error = is_error;
                }
            }
            _ => {}
        }
    }

    pub fn apply_permission_requested(&mut self, params: &Value) {
        if let Ok(req) = serde_json::from_value::<PendingPermission>(params.clone())
            && !req.request_id.is_empty()
        {
            if !self
                .pending_permissions
                .iter()
                .any(|existing| existing.request_id == req.request_id)
            {
                self.pending_permissions.push(req);
            }
            self.summary.status = "awaiting_approval".to_owned();
            self.structure_version = self.structure_version.wrapping_add(1);
        }
    }

    pub fn clear_permission(&mut self, request_id: &str) {
        let before = self.pending_permissions.len();
        self.pending_permissions
            .retain(|p| p.request_id != request_id);
        if self.pending_permissions.len() != before {
            if self.pending_permissions.is_empty() {
                self.summary.status = if self.running {
                    "active".to_owned()
                } else {
                    "idle".to_owned()
                };
            }
            self.structure_version = self.structure_version.wrapping_add(1);
        }
    }

    fn upsert_live_tool(
        &mut self,
        tool_call_id: String,
        name: String,
        args: Value,
        status: ToolStatus,
        output: String,
        is_error: bool,
    ) {
        if let Some(item) = self.live.tools.iter_mut().find(|item| match &item.kind {
            ItemKind::Tool {
                tool_call_id: id, ..
            } => id == &tool_call_id,
            _ => false,
        }) {
            if let ItemKind::Tool {
                name: old_name,
                args: old_args,
                status: old_status,
                output: old_output,
                is_error: old_error,
                ..
            } = &mut item.kind
            {
                if old_name.is_empty() || old_name == "tool" {
                    *old_name = name;
                }
                if !args.is_null() {
                    *old_args = args;
                }
                *old_status = status;
                if !output.is_empty() {
                    *old_output = output;
                }
                *old_error = is_error;
            }
            return;
        }
        self.live.tools.push(TimelineItem {
            id: format!("live:tool:{tool_call_id}"),
            event_id: None,
            ts: String::new(),
            turn: self.turn,
            kind: ItemKind::Tool {
                tool_call_id,
                name,
                args,
                status,
                output,
                is_error,
            },
        });
    }

    pub fn finish_turn(&mut self) {
        self.running = false;
        if self.summary.status == "active" {
            self.summary.status = "idle".to_owned();
        }
        let had = !self.live.is_empty();
        self.live.clear();
        if had {
            self.structure_version = self.structure_version.wrapping_add(1);
        }
        self.pending_prompt = None;
        self.pending_steer = None;
    }

    pub fn remove_pending_user(&mut self, text: &str, steer: bool) {
        let trimmed = text.trim();
        if let Some(index) = self.items.iter().position(|item| match &item.kind {
            ItemKind::User {
                text: item_text,
                steer: item_steer,
                pending: true,
            } => *item_steer == steer && item_text.trim() == trimmed,
            _ => false,
        }) {
            self.items.remove(index);
            self.structure_version = self.structure_version.wrapping_add(1);
        }
    }

    pub fn push_pending_user(&mut self, text: String, steer: bool) -> String {
        let id = format!("pending:{}:{}", self.items.len(), now_marker());
        self.items.push(TimelineItem {
            id: id.clone(),
            event_id: None,
            ts: String::new(),
            // A steer belongs to the turn it interrupts; a prompt opens the next.
            turn: if steer { self.turn } else { self.turn + 1 },
            kind: ItemKind::User {
                text,
                steer,
                pending: true,
            },
        });
        self.structure_version = self.structure_version.wrapping_add(1);
        id
    }
}

pub fn parse_string_array(value: Option<&Value>) -> Vec<String> {
    value
        .and_then(Value::as_array)
        .map(|items| {
            items
                .iter()
                .filter_map(Value::as_str)
                .map(str::to_owned)
                .collect()
        })
        .unwrap_or_default()
}

pub fn parse_turn_usage(payload: &Value) -> Option<TurnUsage> {
    let count = |key: &str| payload.get(key).and_then(Value::as_u64).unwrap_or(0);
    Some(TurnUsage {
        turn: payload.get("turn").and_then(Value::as_u64).unwrap_or(0) as u32,
        model: payload
            .get("model")
            .and_then(Value::as_str)
            .map(str::to_owned),
        totals: UsageTotals {
            turns: 1,
            input_tokens: count("input_tokens"),
            output_tokens: count("output_tokens"),
            reasoning_tokens: payload.get("reasoning_tokens").and_then(Value::as_u64),
            cache_read_tokens: count("cache_read_tokens"),
            cache_write_tokens: count("cache_write_tokens"),
            total_tokens: count("total_tokens"),
            cost_usd: payload
                .get("cost_usd")
                .and_then(Value::as_f64)
                .unwrap_or(0.0),
            cost_from_provider: payload
                .get("cost_from_provider")
                .and_then(Value::as_bool)
                .unwrap_or(false),
        },
    })
}

pub fn tool_summary(name: &str, args: &Value) -> String {
    if !args.is_object() {
        return String::new();
    }
    let get = |key: &str| args.get(key).and_then(Value::as_str).unwrap_or("");
    match name {
        "read" | "write" | "edit" => get("path").to_owned(),
        "ls" | "find" => get("path").to_owned(),
        "grep" => {
            let pattern = get("pattern");
            let path = get("path");
            if path.is_empty() {
                pattern.to_owned()
            } else {
                format!("{pattern} in {path}")
            }
        }
        // A shell call that says what it is for is shown by that; the command
        // is in the detail.
        "bash" | "powershell" | "pwsh" => {
            let description = get("description");
            if description.is_empty() {
                get("command").to_owned()
            } else {
                description.to_owned()
            }
        }
        _ => {
            let text = args.to_string();
            truncate(&text, 80)
        }
    }
}

pub fn truncate(text: &str, max: usize) -> String {
    if text.chars().count() <= max {
        return text.to_owned();
    }
    let mut out: String = text.chars().take(max.saturating_sub(1)).collect();
    out.push('…');
    out
}

pub fn short_id(id: &str) -> String {
    if id.chars().count() <= 8 {
        id.to_owned()
    } else {
        id.chars().take(8).collect()
    }
}

pub fn cwd_basename(cwd: &str) -> Option<String> {
    let trimmed = cwd.trim_end_matches(['/', '\\']);
    let name = trimmed
        .rsplit(['/', '\\'])
        .find(|part| !part.is_empty() && *part != "~")?;
    Some(name.to_owned())
}

fn now_marker() -> u128 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|d| d.as_nanos())
        .unwrap_or(0)
}

#[cfg(test)]
mod memory_run_tests {
    use super::*;
    use serde_json::json;

    fn record(run_id: &str) -> Value {
        json!({
            "seq": 2,
            "run_id": run_id,
            "status": "completed",
            "from_seq": 1, "to_seq": 4,
            "from_event_id": "ev-1", "from_session_id": "s-1", "to_event_id": "ev-4",
            "event_count": 4, "session_count": 1,
            "started_at": "2026-01-01T00:00:00.000Z",
            "finished_at": "2026-01-01T00:00:02.000Z",
            "turn": {
                "model": "m",
                "total_tokens": 12,
                "tools": { "memory_search": 2 }
            }
        })
    }

    #[test]
    fn reads_runs_newest_first_without_embedded_ops() {
        let mut newest = record("memory-5-9");
        newest["seq"] = json!(3);
        let body = json!({ "runs": [newest, record("memory-1-4")] });
        let runs = parse_memory_runs(body.to_string().as_bytes()).expect("parses");
        assert_eq!(runs[0].run_id, "memory-5-9");
        assert_eq!(runs[1].run_id, "memory-1-4");
        assert_eq!(runs[0].seq, 3);
        let turn = runs[1].turn.as_ref().expect("turn");
        assert_eq!(turn.model, "m");
        assert_eq!(
            turn.tools.get("memory_search").and_then(Value::as_u64),
            Some(2)
        );
        assert!(runs[1].error.is_none());
    }

    #[test]
    fn a_run_that_breaks_the_contract_fails_the_read_by_name() {
        let mut broken = record("memory-5-9");
        broken.as_object_mut().unwrap().remove("session_count");
        let body = json!({ "runs": [record("memory-1-4"), broken] });
        let error = parse_memory_runs(body.to_string().as_bytes()).unwrap_err();
        assert!(
            error.contains("memory-5-9") && error.contains("session_count"),
            "{error}"
        );
    }

    #[test]
    fn reads_the_applied_changes_of_one_run() {
        let body = json!({ "changes": [{
            "scope": "project:p",
            "patch_id": "patch-1",
            "applied_at": "2026-01-01T00:00:01.000Z",
            "run_id": "memory-1-4",
            "ops": [
                { "op": "put", "unit": {
                    "id": "u", "scope": "project:p", "content": "c",
                    "supersedes": ["old"],
                    "sources": [{
                        "event_id": "ev-2",
                        "stated_at": "2026-01-01T00:00:01.000Z",
                        "quote": "q"
                    }]
                }},
                { "op": "retire", "id": "old", "reason": "replaced" }
            ]
        }]});
        let changes = parse_memory_changes(body.to_string().as_bytes()).expect("parses");
        assert_eq!(changes.len(), 1);
        assert_eq!(changes[0].scope, "project:p");
        assert_eq!(changes[0].patch_id, "patch-1");
        assert!(matches!(
            &changes[0].ops[0],
            MemoryRunOp::Put { unit }
                if unit.id == "u"
                    && unit.scope == "project:p"
                    && unit.content == "c"
                    && unit.supersedes == vec!["old"]
                    && unit.sources[0].quote == "q"
                    && unit.sources[0].session_id.is_none()
        ));
        assert!(matches!(&changes[0].ops[1], MemoryRunOp::Retire { id, .. } if id == "old"));
    }

    #[test]
    fn an_unknown_memory_operation_fails_the_read() {
        let body = json!({ "changes": [{
            "scope": "global", "patch_id": "p",
            "applied_at": "2026-01-01T00:00:01.000Z", "run_id": "r",
            "ops": [{ "op": "rewrite", "id": "u" }]
        }]});
        let error = parse_memory_changes(body.to_string().as_bytes()).unwrap_err();
        assert!(error.contains("Memory change p"), "{error}");
    }
}

#[cfg(test)]
mod memory_cursor_tests {
    use super::*;

    #[test]
    fn a_missing_cursor_is_a_state_not_an_error() {
        let body = br#"{"error":{"code":"cursor_not_found"}}"#.to_vec();
        assert_eq!(
            parse_memory_cursor(404, Ok(body)),
            MemoryRunCursor::NotCreated
        );
    }

    #[test]
    fn reads_the_position() {
        let body = br#"{"cursor":{"name":"memory/global","seq":1124}}"#.to_vec();
        assert_eq!(
            parse_memory_cursor(200, Ok(body)),
            MemoryRunCursor::At(1124)
        );
    }

    #[test]
    fn a_body_without_a_cursor_is_reported() {
        let body = br#"{"error":{"code":"internal"}}"#.to_vec();
        assert!(matches!(
            parse_memory_cursor(500, Ok(body)),
            MemoryRunCursor::Failed(_)
        ));
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    fn event(kind: &str, payload: Value, actor: &str) -> CanonicalEvent {
        CanonicalEvent {
            event_id: format!("ev-{kind}"),
            session_id: "s1".to_owned(),
            parent_session_id: None,
            ts: "2026-01-01T00:00:00.000Z".to_owned(),
            actor: actor.to_owned(),
            kind: kind.to_owned(),
            payload,
            meta: EventMeta {
                node_id: "n1".to_owned(),
                host_os: "windows".to_owned(),
                project_id: None,
                git_head: None,
            },
            seq: None,
        }
    }

    #[test]
    fn the_working_clock_leaves_out_the_wait_between_turns() {
        let mut data = SessionData::from_summary(SessionSummary::default());
        let item = |turn: u32, ts: &str| TimelineItem {
            id: ts.to_owned(),
            event_id: None,
            ts: ts.to_owned(),
            turn,
            kind: ItemKind::Error {
                text: String::new(),
            },
        };
        data.items = vec![
            item(1, "2026-01-01T10:00:00Z"),
            item(1, "2026-01-01T10:00:30Z"),
            // A day passes before the person asks again.
            item(2, "2026-01-02T10:00:00Z"),
            item(2, "2026-01-02T10:01:00Z"),
            item(2, "not a time"),
        ];
        assert_eq!(data.working_clock(), vec![0.0, 30.0, 30.0, 90.0, 90.0]);
    }

    #[test]
    fn normalized_events_populate_timeline_items() {
        let mut data = SessionData::from_summary(SessionSummary::default());
        let mut e1 = event("thought", json!({ "text": "考える" }), "agent");
        e1.event_id = "ev-1".to_owned();
        let mut e2 = event("assistant_message", json!({ "text": "本文" }), "agent");
        e2.event_id = "ev-2".to_owned();
        let mut e3 = event(
            "tool_call",
            json!({ "tool_call_id": "call-1", "name": "read", "input": { "path": "a.ts" } }),
            "agent",
        );
        e3.event_id = "ev-3".to_owned();
        data.apply_event(&e1);
        data.apply_event(&e2);
        data.apply_event(&e3);
        assert_eq!(data.items.len(), 3);
        assert!(matches!(data.items[0].kind, ItemKind::Thinking { .. }));
        assert!(matches!(data.items[1].kind, ItemKind::AssistantText { .. }));
        assert!(matches!(data.items[2].kind, ItemKind::Tool { .. }));
    }

    #[test]
    fn the_hubs_title_is_the_only_title() {
        let summary = |title: Option<&str>, cwd: Option<&str>, session_id: &str| SessionSummary {
            session_id: session_id.to_owned(),
            cwd: cwd.map(str::to_owned),
            title: title.map(str::to_owned),
            ..Default::default()
        };
        let mut data = SessionData::from_summary(summary(None, Some("C:\\work\\pinest"), "s1"));
        assert_eq!(data.display_title(), "pinest");
        data.apply_event(&event(
            "user_message",
            json!({ "text": "日本語の最初の依頼" }),
            "user",
        ));
        assert_eq!(data.display_title(), "pinest");
        data.apply_summary(summary(Some("Hub の題名"), Some("C:\\work\\pinest"), "s1"));
        assert_eq!(data.display_title(), "Hub の題名");
        let bare = SessionData::from_summary(summary(None, None, "abcdefghijkl"));
        assert_eq!(bare.display_title(), "abcdefgh");
    }

    #[test]
    fn tool_result_merges_into_the_tool_card() {
        let mut data = SessionData::from_summary(SessionSummary::default());
        let mut call_ev = event(
            "tool_call",
            json!({ "tool_call_id": "c1", "name": "read", "input": { "path": "a.ts" } }),
            "agent",
        );
        call_ev.event_id = "ev-call-1".to_owned();
        data.apply_event(&call_ev);

        let mut result_ev = event(
            "tool_result",
            json!({
                "tool_call_id": "c1",
                "name": "read",
                "status": "completed",
                "text": "file contents"
            }),
            "agent",
        );
        result_ev.event_id = "ev-res-1".to_owned();
        data.apply_event(&result_ev);
        assert_eq!(data.items.len(), 1);
        match &data.items[0].kind {
            ItemKind::Tool { status, output, .. } => {
                assert_eq!(*status, ToolStatus::Completed);
                assert_eq!(output, "file contents");
            }
            other => panic!("unexpected item: {other:?}"),
        }
    }

    #[test]
    fn available_commands_replace_the_menu_list() {
        let mut data = SessionData::from_summary(SessionSummary::default());
        data.apply_stream(&json!({
            "kind": "commands",
            "commands": [
                {
                    "name": "review",
                    "description": "Review a change",
                    "source": "prompt"
                },
                { "name": "deploy", "description": "" }
            ]
        }));
        assert!(data.commands_loaded);
        assert_eq!(data.commands.len(), 2);
        assert_eq!(data.commands[0].name, "review");
        assert_eq!(data.commands[0].source_label(), Some("テンプレート"));
        assert_eq!(data.commands[1].source_label(), None);

        data.apply_stream(&json!({
            "kind": "commands",
            "commands": [{ "name": "only", "description": "" }]
        }));
        assert_eq!(data.commands.len(), 1);
        assert_eq!(data.commands[0].name, "only");
    }

    #[test]
    fn live_text_is_replaced_by_the_canonical_assistant_message() {
        let mut data = SessionData::from_summary(SessionSummary::default());
        data.apply_stream(&json!({
            "kind": "text",
            "text": "stream"
        }));
        assert_eq!(data.live_len(), 1);
        data.apply_event(&event(
            "assistant_message",
            json!({ "text": "stream" }),
            "agent",
        ));
        assert_eq!(data.live_len(), 0);
        assert_eq!(data.items.len(), 1);
    }

    #[test]
    fn stream_thought_and_text_are_delta_chunks() {
        let mut data = SessionData::from_summary(SessionSummary::default());
        data.apply_stream(&json!({ "kind": "thought", "text": "考え" }));
        data.apply_stream(&json!({ "kind": "thought", "text": "る" }));
        data.apply_stream(&json!({ "kind": "text", "text": "本文" }));
        assert_eq!(data.live.thinking, "考える");
        assert_eq!(data.live.text, "本文");
        assert!(data.running);
    }

    #[test]
    fn stream_tool_and_config_updates_follow_the_current_shape() {
        let mut data = SessionData::from_summary(SessionSummary::default());
        data.apply_stream(&json!({
            "kind": "tool_start",
            "tool_call_id": "c1",
            "tool_name": "read"
        }));
        assert_eq!(data.live.tools.len(), 1);
        match &data.live.tools[0].kind {
            ItemKind::Tool { name, status, .. } => {
                assert_eq!(name, "read");
                assert_eq!(*status, ToolStatus::Running);
            }
            other => panic!("unexpected live item: {other:?}"),
        }
        data.apply_stream(&json!({
            "kind": "tool_update",
            "tool_call_id": "c1",
            "tool_status": "failed"
        }));
        assert!(matches!(
            &data.live.tools[0].kind,
            ItemKind::Tool {
                status: ToolStatus::Failed,
                is_error: true,
                ..
            }
        ));
        data.apply_stream(&json!({
            "kind": "config",
            "config_options": [{
                "id": "model",
                "category": "model",
                "name": "モデル",
                "current_value": "provider/model",
                "options": []
            }]
        }));
        assert_eq!(data.model.as_deref(), Some("provider/model"));
    }

    #[test]
    fn monitor_note_and_permission_events_update_timeline_and_status() {
        let mut data = SessionData::from_summary(SessionSummary::default());
        data.apply_permission_requested(&json!({
            "session_id": "s1",
            "request_id": "perm-1",
            "tool_name": "bash",
            "title": "git push origin main",
            "options": [
                { "option_id": "allow_once", "name": "Allow", "kind": "allow_once" }
            ]
        }));
        assert!(data.awaiting_approval());
        assert_eq!(data.pending_permissions.len(), 1);

        let mut perm_ev = event(
            "permission",
            json!({
                "request_id": "perm-1",
                "tool_name": "bash",
                "title": "git push origin main",
                "decided_by": "user",
                "decision": "allow"
            }),
            "user",
        );
        perm_ev.event_id = "ev-perm-1".to_owned();
        data.apply_event(&perm_ev);
        assert!(!data.awaiting_approval());
        assert!(data.pending_permissions.is_empty());

        let mut note_ev = event(
            "session_monitor_note",
            json!({
                "phase": "initial",
                "model_type": "llm",
                "model": "monitor-model",
                "content": "関連メモリ: Unity ビルドターゲットは Android",
                "unit_ids": ["mem-1"],
                "target_event_id": "ev-1",
                "duration_ms": 1200,
                "confidence": 0.8
            }),
            "monitor",
        );
        note_ev.event_id = "ev-mon-1".to_owned();
        data.apply_event(&note_ev);
        assert_eq!(data.items.len(), 2);
        match &data.items[1].kind {
            ItemKind::MonitorNote { info } => {
                assert_eq!(info.content, "関連メモリ: Unity ビルドターゲットは Android");
                assert_eq!(info.unit_ids, vec!["mem-1"]);
                assert_eq!(info.phase_label(), "初期");
                assert_eq!(info.model_type_label(), "LLM");
                assert_eq!(info.model, "monitor-model");
                assert_eq!(info.duration_text(), "1.2s");
                assert_eq!(info.confidence, Some(0.8));
                assert_eq!(info.target_event_id.as_deref(), Some("ev-1"));
            }
            other => panic!("unexpected item: {other:?}"),
        }
        assert_eq!(data.stats().monitor_notes, 1);
    }
}
