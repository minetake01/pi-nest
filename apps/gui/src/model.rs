//! Canonical Hub events and the transcript model derived from them.
//!
//! Pi records one `entry` event per Pi session entry. Thinking, text and tool
//! calls are content blocks inside an assistant message, and a tool result is a
//! separate `entry` whose message role is `toolResult`. The GUI therefore never
//! waits for `kind: "thinking"` or `kind: "tool_call"` events.

use std::collections::{HashMap, HashSet};

use serde::{Deserialize, Serialize};
use serde_json::Value;
use sha2::{Digest, Sha256};

/// The custom-entry type the memory plugin uses to record the core it injected.
const MEMORY_CORE_TYPE: &str = "pi-nest/memory-core";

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
    #[serde(default = "one")]
    pub generation: u64,
}

fn one() -> u64 {
    1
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
pub struct HarnessAuthInfo {
    #[serde(default)]
    pub authenticated: bool,
    #[serde(default)]
    pub method: String,
    #[serde(default)]
    pub detail: Option<String>,
}

#[allow(dead_code)]
#[derive(Clone, Debug, Default, Deserialize)]
pub struct HarnessSummary {
    #[serde(default)]
    pub id: String,
    #[serde(default)]
    pub name: String,
    #[serde(default)]
    pub available: bool,
    #[serde(default)]
    pub version: Option<String>,
    #[serde(default)]
    pub supports_steering: bool,
    #[serde(default)]
    pub agents_md_mode: String,
    #[serde(default)]
    pub agents_md_path: Option<String>,
    #[serde(default)]
    pub auth: HarnessAuthInfo,
    #[serde(default)]
    pub error: Option<String>,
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
    #[serde(default)]
    pub harnesses: Vec<HarnessSummary>,
    /// Connection incarnation; a newer epoch replaced an older one.
    #[serde(default)]
    pub epoch: u64,
    #[serde(default)]
    pub registered_at: String,
    #[serde(default)]
    pub last_seen_at: String,
    #[serde(default)]
    pub config: Option<NodeRuntime>,
    #[serde(default)]
    pub sessions: Vec<String>,
}

/// The policy a node is running with, as it reported it on connect.
#[derive(Clone, Debug, Default, Deserialize)]
pub struct NodeRuntime {
    #[serde(default)]
    pub approval_mode: String,
    #[serde(default)]
    pub observer_mode: String,
    #[serde(default)]
    pub observer_model: Option<String>,
    #[serde(default)]
    pub guard_allow: Vec<String>,
}

/// One model a node can run, as `_hub/nodes.models` answered.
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

/// One slash command the session's prompt accepts, as ACP's
/// `available_commands_update` names it. Built-in terminal commands are not
/// here: Pi handles those in its editor, not through `prompt`.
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

/// Reads the `availableCommands` field of a session response or update.
/// A shape the client cannot read is an error, not an empty list: an empty
/// list would read as "this session has no commands".
pub fn parse_slash_commands(value: &Value) -> Result<Vec<SlashCommand>, String> {
    let items = value
        .as_array()
        .ok_or_else(|| "availableCommands is not an array".to_owned())?;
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
                .get("_meta")
                .and_then(|meta| meta.get("pi-nest/source"))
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

/// One node's `_hub/nodes.models` answer: the models it can run right now,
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

/// Reads the `_hub/nodes.models` answer. A malformed answer is an error, not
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

/// Who may write a session right now, and with which fencing token.
#[derive(Clone, Debug, Default, Deserialize)]
pub struct SessionOwnership {
    #[serde(default)]
    pub node_id: String,
    #[serde(default)]
    pub generation: u64,
    #[serde(default)]
    pub writer: Option<OwnershipWriter>,
    #[serde(default)]
    pub node_online: bool,
}
/// Reads the `_hub/sessions.ownership` answer.
///
/// The Hub answers `{ "ownership": {...} }` and `{ "ownership": null }` when no
/// row holds the session. Deserialising the envelope as the object used to
/// succeed with every field defaulted, which is how `gen 0` reached the screen;
/// the shape is checked here and the mistake is a named error.
pub fn parse_ownership(result: &Value) -> Result<Option<SessionOwnership>, String> {
    match result.get("ownership") {
        None => Err("Ownership payload has no ownership field".to_owned()),
        Some(Value::Null) => Ok(None),
        Some(value) => serde_json::from_value(value.clone())
            .map(Some)
            .map_err(|error| format!("Ownership payload: {error}")),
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

/// A non-conversational entry as one line: its type and what it carries,
/// without the envelope fields every entry has.
fn record_line(entry_type: &str, entry: &Value) -> String {
    let mut fields = entry.as_object().cloned().unwrap_or_default();
    for envelope in ["type", "id", "parentId", "timestamp"] {
        fields.remove(envelope);
    }
    if fields.is_empty() {
        return entry_type.to_owned();
    }
    let payload = Value::Object(fields).to_string();
    truncate(&format!("{entry_type} {payload}"), 160)
}

/// Where the meta-runner's `meta/global` cursor stands, as far as the GUI knows.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum MetaCursor {
    /// Not asked yet.
    Unknown,
    /// The Hub has no such cursor: the runner has never committed a range.
    NotCreated,
    At(u64),
    Failed(String),
}

/// Reads the `GET /api/cursors/meta%2Fglobal` answer.
///
/// 404 is the Hub's way of saying the cursor was never written, which is a
/// state, not a failure; anything else without `cursor.seq` is a failure the
/// cursor section has to say out loud.
pub fn parse_meta_cursor(status: u16, body: Result<Vec<u8>, String>) -> MetaCursor {
    let body = match body {
        Ok(body) => body,
        Err(error) => return MetaCursor::Failed(error),
    };
    if status == 404 {
        return MetaCursor::NotCreated;
    }
    let value = match serde_json::from_slice::<Value>(&body) {
        Ok(value) => value,
        Err(error) => return MetaCursor::Failed(format!("cursor: {error}")),
    };
    match value
        .get("cursor")
        .and_then(|cursor| cursor.get("seq"))
        .and_then(Value::as_u64)
    {
        Some(seq) if status == 200 => MetaCursor::At(seq),
        _ => MetaCursor::Failed(format!("HTTP {status}: カーソルを読めませんでした")),
    }
}

#[derive(Clone, Debug, Default, Deserialize)]
pub struct OwnershipWriter {
    #[serde(default)]
    pub client_id: String,
    #[serde(default)]
    pub acquired_at: String,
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

/// One `meta_run` record: what the meta runner did with a range of events.
///
/// The Hub validates the payload on the way in and out (`parseMetaRunPayload`),
/// so every field the contract requires is required here too: a record that
/// does not parse is a contract break to report, not a row to fill with blanks.
#[derive(Clone, Debug, Deserialize)]
pub struct MetaRun {
    /// From the event envelope, not the payload.
    #[serde(default)]
    pub event_id: String,
    #[serde(default)]
    pub seq: u64,
    #[serde(default)]
    pub ts: String,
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
    pub memory_ops: Vec<MetaMemoryOp>,
    pub turn: Option<MetaTurn>,
    pub harness: String,
    pub branch: Option<String>,
    pub commit: Option<String>,
    pub diff: Option<MetaDiff>,
    pub test: String,
    pub test_command: Option<String>,
    pub test_ms: Option<u64>,
    pub shadow: String,
    /// `none`, `pending` (waits for a human) or `rejected`.
    pub promotion: String,
    pub report: Option<String>,
    pub error: Option<String>,
}

/// One Memory operation a run asserted.
#[derive(Clone, Debug, Deserialize)]
#[serde(tag = "op", rename_all = "lowercase")]
pub enum MetaMemoryOp {
    Put {
        id: String,
        scope: String,
        supersedes: Vec<String>,
        sources: Vec<MetaMemorySource>,
    },
    Retire {
        id: String,
        reason: String,
    },
}

/// Where a unit's evidence was said.
#[derive(Clone, Debug, Deserialize)]
pub struct MetaMemorySource {
    pub event_id: String,
    pub session_id: String,
    pub actor: String,
    pub stated_at: String,
    pub quote: String,
}

/// The meta agent's own turn.
#[derive(Clone, Debug, Deserialize)]
pub struct MetaTurn {
    pub model: String,
    pub total_tokens: u64,
    /// Calls per tool, in the order the record lists them.
    pub tools: serde_json::Map<String, Value>,
}

#[derive(Clone, Debug, Deserialize)]
pub struct MetaDiff {
    pub files: u64,
    pub insertions: u64,
    pub deletions: u64,
}

/// Reads one page of `GET /api/events?kind=meta_run`, newest first (the run
/// someone asks about is the last one). One record that does not parse fails
/// the whole read with the run it was: a dropped row would hide a contract
/// break.
pub fn parse_meta_runs(body: &[u8]) -> Result<Vec<MetaRun>, String> {
    let value: Value =
        serde_json::from_slice(body).map_err(|error| format!("meta runs: {error}"))?;
    let events = value
        .get("events")
        .and_then(Value::as_array)
        .ok_or_else(|| "meta runs: the answer has no events".to_owned())?;
    let mut runs = events
        .iter()
        .map(|event| {
            let event_id = event
                .get("event_id")
                .and_then(Value::as_str)
                .unwrap_or_default();
            let payload = event
                .get("payload")
                .cloned()
                .ok_or_else(|| format!("meta run {event_id}: no payload"))?;
            let mut run: MetaRun = serde_json::from_value(payload)
                .map_err(|error| format!("meta run {event_id}: {error}"))?;
            run.event_id = event_id.to_owned();
            run.seq = event
                .get("seq")
                .and_then(Value::as_u64)
                .ok_or_else(|| format!("meta run {event_id}: no seq"))?;
            run.ts = event
                .get("ts")
                .and_then(Value::as_str)
                .unwrap_or_default()
                .to_owned();
            Ok(run)
        })
        .collect::<Result<Vec<_>, String>>()?;
    runs.reverse();
    Ok(runs)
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
    pub observer_judgments: u64,
    pub observer_failures: u64,
    pub guard_blocks: u64,
    pub steers: u64,
    pub compactions: u64,
    pub generation: u64,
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
    #[serde(default = "default_harness")]
    pub harness: String,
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

fn default_harness() -> String {
    "pi".to_owned()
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
            .unwrap_or_else(|| session.title.clone().unwrap_or_default())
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

#[derive(Clone, Debug, Default, Deserialize, Serialize)]
pub struct SteeringEvidence {
    #[serde(default)]
    pub event_id: String,
    #[serde(default)]
    pub quote: String,
}

#[allow(dead_code)]
#[derive(Clone, Debug, Default, Deserialize)]
pub struct BlobDigest {
    #[serde(default)]
    pub key: String,
    #[serde(default)]
    pub sha256: String,
    #[serde(default)]
    pub size: u64,
    #[serde(default)]
    pub content_type: String,
}

#[allow(dead_code)]
#[derive(Clone, Debug, Default, Deserialize)]
pub struct EntryPayload {
    #[serde(default)]
    pub entry: Option<Value>,
    #[serde(default)]
    pub blob: Option<BlobDigest>,
    #[serde(default)]
    pub text: String,
    #[serde(default)]
    pub entry_id: String,
    #[serde(default)]
    pub entry_type: String,
    #[serde(default)]
    pub parent_id: Option<String>,
    #[serde(default)]
    pub timestamp: String,
    #[serde(default)]
    pub evidence: Vec<SteeringEvidence>,
}

#[allow(dead_code)]
#[derive(Clone, Debug, Default)]
pub struct ProxyInfo {
    pub event_id: String,
    pub mode: String,
    pub decision: String,
    pub stage: u8,
    pub content: Option<String>,
    pub summary: Option<String>,
    pub options: Vec<String>,
    pub evidence: Vec<SteeringEvidence>,
    pub unit_ids: Vec<String>,
    pub reason: Option<String>,
    pub suppressed: Option<String>,
    /// The judge failed; the payload says why (`error` on the decision).
    pub error: Option<String>,
    /// The hook the judgment answered (`turn_end`, `tool_call`, …).
    pub hook: Option<String>,
    /// The canonical event the judgment was about.
    pub target_event_id: Option<String>,
    /// Judge latency, so a timed-out call is recognisable.
    pub duration_ms: Option<u64>,
    pub injected: bool,
}

#[derive(Clone, Debug, Default)]
pub struct NeedsHumanInfo {
    pub event_id: Option<String>,
    pub mode: String,
    pub summary: String,
    pub options: Vec<String>,
    pub evidence: Vec<SteeringEvidence>,
    pub unit_ids: Vec<String>,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum ToolStatus {
    Running,
    Completed,
    Failed,
    Unknown,
}

impl ToolStatus {
    pub fn label(self) -> &'static str {
        match self {
            ToolStatus::Running => "running",
            ToolStatus::Completed => "done",
            ToolStatus::Failed => "failed",
            ToolStatus::Unknown => "unknown",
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
    Proxy {
        info: ProxyInfo,
    },
    Guard {
        info: GuardInfo,
    },
    NeedsHuman {
        info: NeedsHumanInfo,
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
    pub message_id: Option<String>,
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
        self.message_id = None;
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
    pub title_override: Option<String>,
    pub derived_title: Option<String>,
    pub error: Option<String>,
    pub load_generation: u64,
    pub structure_version: u64,
    pub live: LiveState,
    pub expanded_thinking: HashSet<String>,
    pub expanded_tools: HashSet<String>,
    pub banner: Option<NeedsHumanInfo>,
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
    /// Who may write the session, as the Hub last reported it.
    pub ownership: Option<SessionOwnership>,
    /// `entry` events whose payload was offloaded to a blob, keyed by event id.
    offloaded: HashMap<String, OffloadedEntry>,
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
    pub generation: u64,
    pub json: String,
}

impl RawEvent {
    fn of(event: &CanonicalEvent) -> RawEvent {
        // In the drawing's order — what, who, the record, where — which a
        // sorted map would lose.
        let mut payload = event.payload.clone();
        // The entry's own copy of the text repeats the payload's summary.
        if let Some(fields) = payload.as_object_mut() {
            fields.remove("text");
        }
        let indent = |json: String| json.replace('\n', "\n  ");
        let pretty = format!(
            "{{\n  \"kind\": {},\n  \"actor\": {},\n  \"payload\": {},\n  \"meta\": {}\n}}",
            Value::from(event.kind.as_str()),
            Value::from(event.actor.as_str()),
            indent(serde_json::to_string_pretty(&payload).unwrap_or_default()),
            serde_json::json!({ "node_id": event.meta.node_id, "generation": event.meta.generation }),
        );
        RawEvent {
            node_id: event.meta.node_id.clone(),
            generation: event.meta.generation,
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

/// A recorded `entry` whose canonical `SessionEntry` lives in a blob.
///
/// The recorder always stores the extracted text next to the digest, so the
/// transcript can show the utterance immediately and the fetched entry then
/// replaces it in place.
#[derive(Clone, Debug)]
pub struct OffloadedEntry {
    pub event: CanonicalEvent,
    pub key: String,
    pub sha256: String,
    requested: bool,
}

#[derive(Clone, Debug)]
pub struct BlobRequest {
    pub event_id: String,
    pub key: String,
    pub sha256: String,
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
            title_override: summary.title.clone(),
            derived_title: None,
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
            load_generation: 0,
            structure_version: 0,
            live: LiveState::default(),
            expanded_thinking: HashSet::new(),
            expanded_tools: HashSet::new(),
            banner: None,
            pending_prompt: None,
            pending_steer: None,
            turn: 0,
            usage: UsageTotals::default(),
            turn_usage: Vec::new(),
            model: None,
            commands: Vec::new(),
            commands_loaded: false,
            ownership: None,
            offloaded: HashMap::new(),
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

    pub fn apply_summary(&mut self, summary: SessionSummary) {
        self.closed = false;
        if self.cwd.is_none() {
            self.cwd = summary.cwd.clone();
        }
        if self.title_override.is_none() {
            self.title_override = summary.title.clone();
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

    pub fn display_title(&self) -> String {
        if let Some(title) = self
            .title_override
            .as_ref()
            .filter(|title| !title.trim().is_empty())
        {
            return title.clone();
        }
        if let Some(title) = self
            .derived_title
            .as_ref()
            .filter(|title| !title.trim().is_empty())
        {
            return title.clone();
        }
        if let Some(cwd) = self.cwd.as_deref()
            && let Some(name) = cwd_basename(cwd)
        {
            return name;
        }
        short_id(&self.summary.session_id)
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
                ItemKind::Proxy { info } => {
                    stats.observer_judgments += 1;
                    if info.error.is_some() {
                        stats.observer_failures += 1;
                    }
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
        if let Some(ownership) = &self.ownership {
            stats.generation = ownership.generation;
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

    pub fn apply_event(&mut self, event: &CanonicalEvent, _show_silent: bool) {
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
                if let Some(title) = event.payload.get("title").and_then(Value::as_str)
                    && !title.trim().is_empty()
                {
                    self.title_override = Some(title.to_owned());
                }
                if let Some(harness) = event.payload.get("harness").and_then(Value::as_str)
                    && !harness.trim().is_empty()
                {
                    self.summary.harness = harness.to_owned();
                }
                self.closed = false;
            }
            "session_workspace" => {
                if let Some(cwd) = event.payload.get("cwd").and_then(Value::as_str) {
                    self.cwd = Some(cwd.to_owned());
                }
                let project = event.payload.get("project_id").and_then(Value::as_str);
                self.summary.project_id = project.map(str::to_owned);
                self.push(
                    event,
                    "workspace",
                    ItemKind::System {
                        kind: "session_workspace".to_owned(),
                        text: format!("ワークスペースを移動（{}）", project.unwrap_or("未所属")),
                    },
                );
            }
            "user_message" => {
                let text = event
                    .payload
                    .get("text")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                // `UserMessagePayload.source`: the observer's steering is
                // recorded as a user message of its own source.
                let steer =
                    event.payload.get("source").and_then(Value::as_str) == Some("observer_steer");
                if !steer {
                    self.turn = self.turn.saturating_add(1);
                }
                if self.derived_title.is_none() && !text.trim().is_empty() {
                    let first_line = text.lines().next().unwrap_or_default().trim();
                    if !first_line.is_empty() {
                        self.derived_title = Some(first_line.chars().take(60).collect());
                    }
                }
                // Drop optimistic pending user message matching this text.
                if let Some(pos) = self.items.iter().rposition(|item| {
                    matches!(
                        &item.kind,
                        ItemKind::User { pending: true, text: t, .. } if t == &text
                    )
                }) {
                    self.items.remove(pos);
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
                // The record's shape is `@pi-nest/shared`'s `ToolResultPayload`:
                // the output is `text`, and a call that did not complete says so
                // in `status`.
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
            "observer_note" => {
                let delivered = event
                    .payload
                    .get("delivered")
                    .and_then(Value::as_str)
                    .unwrap_or("ui_only")
                    .to_owned();
                let content = event
                    .payload
                    .get("content")
                    .and_then(Value::as_str)
                    .map(str::to_owned);
                let unit_ids = event
                    .payload
                    .get("unit_ids")
                    .and_then(Value::as_array)
                    .map(|arr| {
                        arr.iter()
                            .filter_map(Value::as_str)
                            .map(str::to_owned)
                            .collect()
                    })
                    .unwrap_or_default();
                let evidence = event
                    .payload
                    .get("evidence")
                    .cloned()
                    .and_then(|v| serde_json::from_value::<Vec<SteeringEvidence>>(v).ok())
                    .unwrap_or_default();
                let info = ProxyInfo {
                    event_id: event.event_id.clone(),
                    mode: event
                        .payload
                        .get("mode")
                        .and_then(Value::as_str)
                        .unwrap_or("active")
                        .to_owned(),
                    decision: delivered.clone(),
                    stage: 2,
                    content,
                    summary: None,
                    options: Vec::new(),
                    evidence,
                    unit_ids,
                    reason: None,
                    suppressed: None,
                    error: None,
                    hook: Some("memory_recall".to_owned()),
                    target_event_id: event
                        .payload
                        .get("target_event_id")
                        .and_then(Value::as_str)
                        .map(str::to_owned),
                    duration_ms: event.payload.get("duration_ms").and_then(Value::as_u64),
                    injected: delivered == "steer",
                };
                self.push(event, "observer", ItemKind::Proxy { info });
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
                    .unwrap_or("コンテキストを圧縮しました")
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
            "meta_run" => {
                let status = event
                    .payload
                    .get("status")
                    .and_then(Value::as_str)
                    .unwrap_or("completed");
                self.push(
                    event,
                    "meta_run",
                    ItemKind::System {
                        kind: "meta_run".to_owned(),
                        text: format!("Meta 実行（{status}）"),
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

    #[allow(dead_code)]
    fn apply_entry_event(&mut self, event: &CanonicalEvent) {
        let payload: EntryPayload = match serde_json::from_value(event.payload.clone()) {
            Ok(payload) => payload,
            Err(error) => {
                self.push(
                    event,
                    "bad-entry",
                    ItemKind::Error {
                        text: format!("記録の payload が不正です: {error}"),
                    },
                );
                return;
            }
        };

        if let Some(entry) = payload.entry.as_ref() {
            self.render_entry(event, &payload, entry);
            return;
        }

        let text = if payload.text.trim().is_empty() {
            format!(
                "Large entry offloaded to a blob ({} bytes)",
                payload.blob.as_ref().map_or(0, |b| b.size)
            )
        } else {
            payload.text.clone()
        };
        let kind = if event.kind == "steer" && event.actor == "proxy" {
            ItemKind::Proxy {
                info: ProxyInfo {
                    event_id: event.event_id.clone(),
                    mode: "active".to_owned(),
                    decision: "steer".to_owned(),
                    stage: 2,
                    content: Some(text),
                    evidence: payload.evidence.clone(),
                    injected: true,
                    ..Default::default()
                },
            }
        } else if event.actor == "user" {
            if event.kind != "steer" {
                self.begin_turn();
            }
            ItemKind::User {
                text,
                steer: event.kind == "steer",
                pending: false,
            }
        } else {
            ItemKind::AssistantText {
                text,
                streaming: false,
            }
        };
        self.push(event, "blob", kind);
        let Some(blob) = payload.blob else {
            return;
        };
        self.offloaded.insert(
            event.event_id.clone(),
            OffloadedEntry {
                event: event.clone(),
                key: blob.key,
                sha256: blob.sha256,
                requested: false,
            },
        );
    }

    /// Returns the next blob that still needs a fetch and marks it in flight.
    pub fn next_blob_request(&mut self) -> Option<BlobRequest> {
        let (event_id, entry) = self
            .offloaded
            .iter_mut()
            .find(|(_, entry)| !entry.requested)?;
        entry.requested = true;
        Some(BlobRequest {
            event_id: event_id.clone(),
            key: entry.key.clone(),
            sha256: entry.sha256.clone(),
        })
    }

    pub fn has_offloaded(&self) -> bool {
        !self.offloaded.is_empty()
    }

    pub fn clear_offloaded(&mut self) {
        self.offloaded.clear();
    }

    /// Drops a blob that will not be rendered (fetch failure or a reload).
    pub fn drop_blob(&mut self, event_id: &str) -> bool {
        self.offloaded.remove(event_id).is_some()
    }

    /// Renders the canonical entry that the placeholder was standing in for.
    /// Returns false when the event is no longer pending (a reload raced the
    /// fetch), which is the only case where the content is discarded.
    pub fn resolve_blob(&mut self, event_id: &str, entry: &Value) -> bool {
        let Some(offloaded) = self.offloaded.remove(event_id) else {
            return false;
        };
        let Ok(payload) = serde_json::from_value::<EntryPayload>(offloaded.event.payload.clone())
        else {
            return false;
        };
        let placeholder = format!("{event_id}:blob");
        let replace_at = self.items.iter().position(|item| item.id == placeholder);
        if let Some(index) = replace_at {
            self.items.remove(index);
        }
        let start = self.items.len();
        self.render_entry(&offloaded.event, &payload, entry);
        if let Some(index) = replace_at {
            let rendered: Vec<TimelineItem> = self.items.drain(start..).collect();
            for (offset, item) in rendered.into_iter().enumerate() {
                self.items.insert(index + offset, item);
            }
            self.structure_version = self.structure_version.wrapping_add(1);
        }
        true
    }

    fn render_entry(&mut self, event: &CanonicalEvent, payload: &EntryPayload, entry: &Value) {
        let entry_type = entry
            .get("type")
            .and_then(Value::as_str)
            .unwrap_or("unknown");
        match entry_type {
            "message" => {
                let Some(message) = entry.get("message") else {
                    self.push(
                        event,
                        "no-message",
                        ItemKind::Error {
                            text: "message entry has no message object".to_owned(),
                        },
                    );
                    return;
                };
                let role = message
                    .get("role")
                    .and_then(Value::as_str)
                    .unwrap_or("unknown");
                match role {
                    "user" => {
                        let text = content_text(message.get("content"));
                        if text.trim().is_empty() {
                            return;
                        }
                        if event.kind == "steer" && event.actor == "proxy" {
                            self.merge_proxy_injection(&event.event_id, &text, &payload.evidence);
                        } else {
                            let steer = event.kind == "steer";
                            self.remove_pending_user(&text, steer);
                            if !steer {
                                self.begin_turn();
                            }
                            self.derive_title(&text);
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
                    }
                    "assistant" => self.apply_assistant(event, message),
                    "toolResult" => self.apply_tool_result(event, message),
                    "system" => {
                        let text = content_text(message.get("content"));
                        if !text.trim().is_empty() {
                            self.push(
                                event,
                                "system",
                                ItemKind::System {
                                    kind: "system".to_owned(),
                                    text,
                                },
                            );
                        }
                    }
                    "custom" => {
                        let display = message
                            .get("display")
                            .and_then(Value::as_bool)
                            .unwrap_or(true);
                        // A hidden record is still a record: the memory
                        // core is appended this way (`display:false`), and a
                        // transcript that drops it entirely makes an injection
                        // that shaped the turn invisible.
                        let text = content_text(message.get("content"));
                        let custom_type = message
                            .get("customType")
                            .and_then(Value::as_str)
                            .unwrap_or_default();
                        if !text.trim().is_empty() {
                            self.push(
                                event,
                                "custom",
                                ItemKind::System {
                                    kind: if custom_type == MEMORY_CORE_TYPE {
                                        "memory_core".to_owned()
                                    } else if display {
                                        "custom".to_owned()
                                    } else {
                                        "hidden_record".to_owned()
                                    },
                                    text,
                                },
                            );
                        }
                    }
                    "bashExecution" => {
                        let command = message
                            .get("command")
                            .and_then(Value::as_str)
                            .unwrap_or_default();
                        let output = message
                            .get("output")
                            .and_then(Value::as_str)
                            .unwrap_or_default();
                        let exit = message.get("exitCode").and_then(Value::as_i64);
                        self.push(
                            event,
                            "bash",
                            ItemKind::Tool {
                                tool_call_id: format!("bash:{}", event.event_id),
                                name: "bash".to_owned(),
                                args: serde_json::json!({ "command": command }),
                                status: if exit == Some(0) || exit.is_none() {
                                    ToolStatus::Completed
                                } else {
                                    ToolStatus::Failed
                                },
                                output: output.to_owned(),
                                is_error: exit.is_some_and(|code| code != 0),
                            },
                        );
                    }
                    "branchSummary" | "compactionSummary" => {
                        let summary = message
                            .get("summary")
                            .and_then(Value::as_str)
                            .unwrap_or_default();
                        self.push(
                            event,
                            "summary",
                            ItemKind::System {
                                kind: role.to_owned(),
                                text: summary.to_owned(),
                            },
                        );
                    }
                    other => {
                        self.push(
                            event,
                            "role",
                            ItemKind::System {
                                kind: other.to_owned(),
                                text: format!("未対応のメッセージ role: {other}"),
                            },
                        );
                    }
                }
            }
            "custom_message" => {
                // Pi writes extension-injected messages as `custom_message`, and
                // a record with `display:false` is still a record: the memory
                // core arrives this way, and dropping it hides an injection that
                // shaped the turn.
                let display = entry
                    .get("display")
                    .and_then(Value::as_bool)
                    .unwrap_or(true);
                let custom_type = entry
                    .get("customType")
                    .and_then(Value::as_str)
                    .unwrap_or_default();
                let text = content_text(entry.get("content"));
                let text = if text.trim().is_empty() {
                    custom_type.to_owned()
                } else {
                    text
                };
                self.push(
                    event,
                    "custom-message",
                    ItemKind::System {
                        kind: if custom_type == MEMORY_CORE_TYPE {
                            "memory_core".to_owned()
                        } else if display {
                            "custom_message".to_owned()
                        } else {
                            "hidden_record".to_owned()
                        },
                        text,
                    },
                );
            }
            "compaction" => {
                let summary = entry
                    .get("summary")
                    .and_then(Value::as_str)
                    .unwrap_or_default();
                self.push(
                    event,
                    "compaction",
                    ItemKind::System {
                        kind: "compaction".to_owned(),
                        text: summary.to_owned(),
                    },
                );
            }
            "branch_summary" => {
                let summary = entry
                    .get("summary")
                    .and_then(Value::as_str)
                    .unwrap_or_default();
                self.push(
                    event,
                    "branch-summary",
                    ItemKind::System {
                        kind: "branch_summary".to_owned(),
                        text: summary.to_owned(),
                    },
                );
            }
            "session_info" => {
                if let Some(name) = entry.get("name").and_then(Value::as_str)
                    && !name.trim().is_empty()
                {
                    self.title_override = Some(name.to_owned());
                }
            }
            "model_change" => {
                let provider = entry
                    .get("provider")
                    .and_then(Value::as_str)
                    .unwrap_or_default();
                let model = entry
                    .get("modelId")
                    .and_then(Value::as_str)
                    .unwrap_or_default();
                // The session runs on what it last switched to, until a turn's
                // usage says which model actually answered.
                if !model.is_empty() {
                    self.model = Some(if provider.is_empty() {
                        model.to_owned()
                    } else {
                        format!("{provider}/{model}")
                    });
                }
                self.push(
                    event,
                    "model",
                    ItemKind::System {
                        kind: "model_change".to_owned(),
                        text: format!("Model: {provider}/{model}"),
                    },
                );
            }
            // The selection is a first-class part of the record: the chat bar
            // and the trajectory both read it, and hiding it would make a
            // thinking-level switch invisible next to the model switches.
            "thinking_level_change" => {
                let level = entry
                    .get("thinkingLevel")
                    .and_then(Value::as_str)
                    .unwrap_or_default();
                self.push(
                    event,
                    "thinking-level",
                    ItemKind::System {
                        kind: "thinking_level_change".to_owned(),
                        text: format!("Thinking: {level}"),
                    },
                );
            }
            // These carry no conversation, but a silent drop is how the memory
            // core went missing; they are recorded as one faint line each.
            "usage" | "label" | "context_edit" | "custom" => {
                self.push(
                    event,
                    "entry-record",
                    ItemKind::System {
                        kind: "hidden_record".to_owned(),
                        text: record_line(entry_type, entry),
                    },
                );
            }
            other => {
                self.push(
                    event,
                    "entry-type",
                    ItemKind::System {
                        kind: other.to_owned(),
                        text: format!("未対応の記録種別: {other}"),
                    },
                );
            }
        }
    }

    fn apply_assistant(&mut self, event: &CanonicalEvent, message: &Value) {
        let content = message.get("content");
        let mut index = 0usize;
        let mut emitted = false;
        if let Some(items) = content.and_then(Value::as_array) {
            for block in items {
                let block_type = block.get("type").and_then(Value::as_str).unwrap_or("");
                match block_type {
                    "text" => {
                        let text = block
                            .get("text")
                            .and_then(Value::as_str)
                            .unwrap_or_default();
                        if !text.is_empty() {
                            self.push(
                                event,
                                &format!("text{index}"),
                                ItemKind::AssistantText {
                                    text: text.to_owned(),
                                    streaming: false,
                                },
                            );
                            emitted = true;
                            index += 1;
                        }
                    }
                    "thinking" => {
                        let text = block
                            .get("thinking")
                            .and_then(Value::as_str)
                            .unwrap_or_default();
                        if !text.is_empty() {
                            self.push(
                                event,
                                &format!("think{index}"),
                                ItemKind::Thinking {
                                    text: text.to_owned(),
                                    redacted: block
                                        .get("redacted")
                                        .and_then(Value::as_bool)
                                        .unwrap_or(false),
                                },
                            );
                            emitted = true;
                            index += 1;
                        }
                    }
                    "toolCall" => {
                        let id = block
                            .get("id")
                            .and_then(Value::as_str)
                            .unwrap_or_default()
                            .to_owned();
                        let name = block
                            .get("name")
                            .and_then(Value::as_str)
                            .unwrap_or("tool")
                            .to_owned();
                        let args = block.get("arguments").cloned().unwrap_or(Value::Null);
                        self.upsert_tool(
                            event,
                            &id,
                            &name,
                            args,
                            ToolStatus::Running,
                            String::new(),
                            false,
                        );
                        emitted = true;
                    }
                    _ => {}
                }
            }
        } else if let Some(text) = content.and_then(Value::as_str)
            && !text.is_empty()
        {
            self.push(
                event,
                "text",
                ItemKind::AssistantText {
                    text: text.to_owned(),
                    streaming: false,
                },
            );
            emitted = true;
        }

        let stop = message
            .get("stopReason")
            .and_then(Value::as_str)
            .unwrap_or("");
        if stop == "error" {
            let error = message
                .get("errorMessage")
                .and_then(Value::as_str)
                .unwrap_or("Agent stopped with an error");
            self.push(
                event,
                "error",
                ItemKind::Error {
                    text: error.to_owned(),
                },
            );
        } else if !emitted {
            self.push(
                event,
                "empty",
                ItemKind::System {
                    kind: "assistant".to_owned(),
                    text: "Assistant returned an empty message".to_owned(),
                },
            );
        }

        // The persisted assistant entry supersedes the live text overlay. Tool
        // calls are merged into canonical tool cards first.
        self.finish_live_assistant(event);
    }

    fn apply_tool_result(&mut self, event: &CanonicalEvent, message: &Value) {
        let id = message
            .get("toolCallId")
            .and_then(Value::as_str)
            .unwrap_or_default()
            .to_owned();
        let name = message
            .get("toolName")
            .and_then(Value::as_str)
            .unwrap_or("tool")
            .to_owned();
        let output = content_text(message.get("content"));
        let is_error = message
            .get("isError")
            .and_then(Value::as_bool)
            .unwrap_or(false);
        let status = if is_error {
            ToolStatus::Failed
        } else {
            ToolStatus::Completed
        };
        self.live.tools.retain(|item| match &item.kind {
            ItemKind::Tool { tool_call_id, .. } => tool_call_id != &id,
            _ => true,
        });
        self.tool_finished.insert(
            id.clone(),
            ToolResultRef {
                ts: event.ts.clone(),
                event_id: event.event_id.clone(),
            },
        );
        self.upsert_tool(event, &id, &name, Value::Null, status, output, is_error);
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

    #[allow(clippy::too_many_arguments)]
    fn upsert_tool(
        &mut self,
        event: &CanonicalEvent,
        tool_call_id: &str,
        name: &str,
        args: Value,
        status: ToolStatus,
        output: String,
        is_error: bool,
    ) {
        if let Some(item) = self.items.iter_mut().rev().find(|item| match &item.kind {
            ItemKind::Tool {
                tool_call_id: id, ..
            } => id == tool_call_id,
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
                if !name.is_empty() && name != "tool" {
                    *old_name = name.to_owned();
                }
                if !args.is_null() {
                    *old_args = args;
                }
                if status != ToolStatus::Running || *old_status == ToolStatus::Unknown {
                    *old_status = status;
                }
                if !output.is_empty() {
                    *old_output = output;
                }
                *old_error = is_error;
            }
            self.structure_version = self.structure_version.wrapping_add(1);
            return;
        }

        self.push(
            event,
            &format!("tool-{tool_call_id}"),
            ItemKind::Tool {
                tool_call_id: tool_call_id.to_owned(),
                name: name.to_owned(),
                args,
                status,
                output,
                is_error,
            },
        );
    }

    fn merge_proxy_injection(&mut self, event_id: &str, text: &str, evidence: &[SteeringEvidence]) {
        let needle = text.trim();
        if let Some(item) = self.items.iter_mut().rev().find(|item| match &item.kind {
            ItemKind::Proxy { info } => {
                info.decision == "steer" && info.content.as_deref().map(str::trim) == Some(needle)
            }
            _ => false,
        }) {
            if let ItemKind::Proxy { info } = &mut item.kind {
                info.injected = true;
                if evidence.len() > info.evidence.len() {
                    info.evidence = evidence.to_vec();
                }
            }
            self.structure_version = self.structure_version.wrapping_add(1);
            return;
        }
        self.push(
            &CanonicalEvent {
                event_id: event_id.to_owned(),
                session_id: self.summary.session_id.clone(),
                parent_session_id: None,
                ts: String::new(),
                actor: "proxy".to_owned(),
                kind: "steer".to_owned(),
                payload: Value::Null,
                meta: EventMeta {
                    node_id: String::new(),
                    host_os: String::new(),
                    project_id: None,
                    git_head: None,
                    generation: 1,
                },
                seq: None,
            },
            "proxy-entry",
            ItemKind::Proxy {
                info: ProxyInfo {
                    event_id: event_id.to_owned(),
                    mode: "active".to_owned(),
                    decision: "steer".to_owned(),
                    stage: 2,
                    content: Some(text.to_owned()),
                    evidence: evidence.to_vec(),
                    injected: true,
                    ..Default::default()
                },
            },
        );
    }

    fn finish_live_assistant(&mut self, event: &CanonicalEvent) {
        let tools = std::mem::take(&mut self.live.tools);
        for tool in tools {
            if let ItemKind::Tool {
                tool_call_id,
                name,
                args,
                status,
                output,
                is_error,
            } = tool.kind
            {
                self.upsert_tool(event, &tool_call_id, &name, args, status, output, is_error);
            }
        }
        let had = !self.live.text.is_empty() || !self.live.thinking.is_empty();
        self.live.clear_text();
        if had {
            self.structure_version = self.structure_version.wrapping_add(1);
        }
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

    pub fn apply_stream(&mut self, params: &Value) {
        let Some(kind) = params.get("kind").and_then(Value::as_str) else {
            return;
        };
        match kind {
            "assistant_delta" => {
                if let Some(delta) = params.get("delta").and_then(Value::as_str) {
                    self.live.text.push_str(delta);
                    self.running = true;
                }
            }
            "thought" => {
                if let Some(delta) = params.get("delta").and_then(Value::as_str) {
                    self.live.thinking.push_str(delta);
                    self.running = true;
                }
            }
            "available_commands" => {
                if let Some(commands) = params.get("commands")
                    && let Ok(parsed) = parse_slash_commands(commands)
                {
                    self.commands = parsed;
                    self.commands_loaded = true;
                }
            }
            "tool_call" => {
                let id = params
                    .get("tool_call_id")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                let name = params
                    .get("name")
                    .and_then(Value::as_str)
                    .unwrap_or("tool")
                    .to_owned();
                let args = params.get("input").cloned().unwrap_or(Value::Null);
                self.upsert_live_tool(id, name, args, ToolStatus::Running, String::new(), false);
                self.running = true;
            }
            "tool_result" => {
                let id = params
                    .get("tool_call_id")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                let is_error = params
                    .get("is_error")
                    .and_then(Value::as_bool)
                    .unwrap_or(false);
                let output = params
                    .get("output")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                let status = if is_error {
                    ToolStatus::Failed
                } else {
                    ToolStatus::Completed
                };
                if let Some(item) = self.live.tools.iter_mut().find(|item| match &item.kind {
                    ItemKind::Tool { tool_call_id, .. } => tool_call_id == &id,
                    _ => false,
                }) && let ItemKind::Tool {
                    status: old,
                    output: old_output,
                    is_error: old_error,
                    ..
                } = &mut item.kind
                {
                    *old = status;
                    if !output.is_empty() {
                        *old_output = output;
                    }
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

    pub fn apply_update(&mut self, update: &Value) {
        let Some(kind) = update.get("sessionUpdate").and_then(Value::as_str) else {
            return;
        };
        match kind {
            "agent_message_chunk" => {
                let message_id = update
                    .get("messageId")
                    .and_then(Value::as_str)
                    .map(str::to_owned);
                if message_id != self.live.message_id && !self.live.text.is_empty() {
                    self.live.text.clear();
                    self.live.thinking.clear();
                }
                self.live.message_id = message_id;
                if let Some(text) = update
                    .get("content")
                    .and_then(|content| content.get("text"))
                    .and_then(Value::as_str)
                {
                    self.live.text.push_str(text);
                    self.running = true;
                }
            }
            "agent_thought_chunk" => {
                if let Some(text) = update
                    .get("content")
                    .and_then(|content| content.get("text"))
                    .and_then(Value::as_str)
                {
                    self.live.thinking.push_str(text);
                    self.running = true;
                }
            }
            "available_commands_update" => {
                let Some(commands) = update.get("availableCommands") else {
                    return;
                };
                if let Ok(commands) = parse_slash_commands(commands) {
                    self.commands = commands;
                    self.commands_loaded = true;
                }
            }
            "tool_call" => {
                let id = update
                    .get("toolCallId")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                let name = update
                    .get("name")
                    .or_else(|| update.get("title"))
                    .and_then(Value::as_str)
                    .unwrap_or("tool")
                    .to_owned();
                let args = update.get("rawInput").cloned().unwrap_or(Value::Null);
                self.upsert_live_tool(id, name, args, ToolStatus::Running, String::new(), false);
                self.running = true;
            }
            "tool_call_update" => {
                let id = update
                    .get("toolCallId")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                let status = match update.get("status").and_then(Value::as_str) {
                    Some("completed") => ToolStatus::Completed,
                    Some("failed") => ToolStatus::Failed,
                    _ => ToolStatus::Running,
                };
                let output = tool_content_text(update.get("content"))
                    .or_else(|| {
                        update
                            .get("rawOutput")
                            .and_then(|value| value.get("content"))
                            .map(|value| content_text(Some(value)))
                    })
                    .unwrap_or_default();
                let is_error = status == ToolStatus::Failed;
                if let Some(item) = self.live.tools.iter_mut().find(|item| match &item.kind {
                    ItemKind::Tool { tool_call_id, .. } => tool_call_id == &id,
                    _ => false,
                }) && let ItemKind::Tool {
                    status: old,
                    output: old_output,
                    is_error: old_error,
                    ..
                } = &mut item.kind
                {
                    *old = status;
                    if !output.is_empty() {
                        *old_output = output;
                    }
                    *old_error = is_error;
                }
            }
            _ => {}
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

    #[allow(dead_code)]
    pub fn apply_proxy_notification(&mut self, params: &Value) {
        let event_id = params
            .get("event_id")
            .and_then(Value::as_str)
            .unwrap_or_default();
        let decision = params
            .get("decision")
            .and_then(Value::as_str)
            .unwrap_or("silent");
        let mode = params
            .get("mode")
            .and_then(Value::as_str)
            .unwrap_or("shadow");
        if decision == "silent" || decision == "needs_human" {
            return;
        }
        if let Some(item) = self.items.iter_mut().rev().find(|item| match &item.kind {
            ItemKind::Proxy { info } => info.event_id == event_id,
            _ => false,
        }) {
            if let ItemKind::Proxy { info } = &mut item.kind {
                info.mode = mode.to_owned();
                info.decision = decision.to_owned();
                info.stage = params.get("stage").and_then(Value::as_u64).unwrap_or(2) as u8;
                if let Some(content) = params.get("content").and_then(Value::as_str) {
                    info.content = Some(content.to_owned());
                }
            }
            return;
        }
        let info = ProxyInfo {
            event_id: event_id.to_owned(),
            mode: mode.to_owned(),
            decision: decision.to_owned(),
            stage: params.get("stage").and_then(Value::as_u64).unwrap_or(2) as u8,
            content: params
                .get("content")
                .and_then(Value::as_str)
                .map(str::to_owned),
            evidence: parse_evidence(params.get("evidence")),
            unit_ids: parse_string_array(params.get("unit_ids")),
            ..Default::default()
        };
        self.items.push(TimelineItem {
            id: format!("proxy-notification:{event_id}"),
            event_id: Some(event_id.to_owned()),
            ts: String::new(),
            turn: self.turn,
            kind: ItemKind::Proxy { info },
        });
        self.structure_version = self.structure_version.wrapping_add(1);
    }

    pub fn apply_observer_note_notification(&mut self, params: &Value) {
        let content = params
            .get("content")
            .and_then(Value::as_str)
            .unwrap_or_default()
            .to_owned();
        if content.trim().is_empty() {
            return;
        }
        let delivered = params
            .get("delivered")
            .and_then(Value::as_str)
            .unwrap_or("ui_only")
            .to_owned();
        let unit_ids = parse_string_array(params.get("unit_ids"));
        let info = ProxyInfo {
            event_id: format!("live-observer-{}", self.items.len()),
            mode: "active".to_owned(),
            decision: delivered.clone(),
            stage: 2,
            content: Some(content),
            unit_ids,
            hook: Some("memory_recall".to_owned()),
            injected: delivered == "steer",
            ..Default::default()
        };
        self.items.push(TimelineItem {
            id: format!("observer-live:{}", self.items.len()),
            event_id: None,
            ts: String::new(),
            turn: self.turn,
            kind: ItemKind::Proxy { info },
        });
        self.structure_version = self.structure_version.wrapping_add(1);
    }

    pub fn clear_banner(&mut self) {
        self.banner = None;
    }

    pub fn derive_title(&mut self, text: &str) {
        if self.derived_title.is_some() {
            return;
        }
        let first = text
            .lines()
            .map(str::trim)
            .find(|line| !line.is_empty())
            .unwrap_or("")
            .trim_matches(|c: char| c == '#' || c == '*' || c.is_whitespace());
        if first.is_empty() {
            return;
        }
        let mut title = String::new();
        for (n, ch) in first.chars().enumerate() {
            if n >= 52 {
                title.push('…');
                break;
            }
            title.push(ch);
        }
        self.derived_title = Some(title);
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

/// The recorder hashes the exact bytes it stores. A blob that no longer
/// matches its digest is not the entry the session recorded, so it must never
/// be rendered.
pub fn blob_digest_matches(bytes: &[u8], expected: &str) -> bool {
    use std::fmt::Write;

    if expected.len() != 64 {
        return false;
    }
    let digest = Sha256::digest(bytes);
    let mut actual = String::with_capacity(64);
    for byte in digest {
        let _ = write!(actual, "{byte:02x}");
    }
    actual == expected
}

#[allow(dead_code)]
pub fn parse_evidence(value: Option<&Value>) -> Vec<SteeringEvidence> {
    value
        .and_then(Value::as_array)
        .map(|items| {
            items
                .iter()
                .filter_map(|item| serde_json::from_value(item.clone()).ok())
                .collect()
        })
        .unwrap_or_default()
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

#[allow(dead_code)]
pub fn parse_proxy_decision(payload: &Value, event_id: &str) -> Option<ProxyInfo> {
    let decision = payload.get("decision")?.as_str()?.to_owned();
    Some(ProxyInfo {
        event_id: event_id.to_owned(),
        mode: payload
            .get("mode")
            .and_then(Value::as_str)
            .unwrap_or("shadow")
            .to_owned(),
        decision,
        stage: payload.get("stage").and_then(Value::as_u64).unwrap_or(2) as u8,
        content: payload
            .get("content")
            .and_then(Value::as_str)
            .map(str::to_owned),
        summary: payload
            .get("summary")
            .and_then(Value::as_str)
            .map(str::to_owned),
        options: parse_string_array(payload.get("options")),
        evidence: parse_evidence(payload.get("evidence")),
        unit_ids: parse_string_array(payload.get("unit_ids")),
        reason: payload
            .get("reason")
            .and_then(Value::as_str)
            .map(str::to_owned),
        suppressed: payload
            .get("suppressed")
            .and_then(Value::as_str)
            .map(str::to_owned),
        error: payload
            .get("error")
            .and_then(Value::as_str)
            .map(str::to_owned),
        hook: payload
            .get("hook")
            .and_then(Value::as_str)
            .map(str::to_owned),
        target_event_id: payload
            .get("target_event_id")
            .and_then(Value::as_str)
            .map(str::to_owned),
        duration_ms: payload.get("duration_ms").and_then(Value::as_u64),
        injected: payload.get("decision").and_then(Value::as_str) == Some("steer")
            && payload.get("mode").and_then(Value::as_str) == Some("active"),
    })
}

#[allow(dead_code)]
pub fn parse_guard_decision(payload: &Value, event_id: &str) -> Option<GuardInfo> {
    let outcome = payload.get("outcome")?.as_str()?.to_owned();
    Some(GuardInfo {
        event_id: event_id.to_owned(),
        mode: payload
            .get("mode")
            .and_then(Value::as_str)
            .unwrap_or("active")
            .to_owned(),
        outcome,
        action: payload
            .get("action")
            .and_then(Value::as_str)
            .map(str::to_owned),
        detail: payload
            .get("detail")
            .and_then(Value::as_str)
            .unwrap_or_default()
            .to_owned(),
        tool_name: payload
            .get("tool_name")
            .and_then(Value::as_str)
            .unwrap_or_default()
            .to_owned(),
        tool_call_id: payload
            .get("tool_call_id")
            .and_then(Value::as_str)
            .map(str::to_owned),
        command: payload
            .get("command")
            .and_then(Value::as_str)
            .map(str::to_owned),
    })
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

#[allow(dead_code)]
pub fn parse_needs_human(payload: &Value, event_id: Option<String>) -> Option<NeedsHumanInfo> {
    let summary = payload.get("summary")?.as_str()?.to_owned();
    Some(NeedsHumanInfo {
        event_id,
        mode: payload
            .get("mode")
            .and_then(Value::as_str)
            .unwrap_or("active")
            .to_owned(),
        summary,
        options: parse_string_array(payload.get("options")),
        evidence: parse_evidence(payload.get("evidence")),
        unit_ids: parse_string_array(payload.get("unit_ids")),
    })
}

pub fn content_text(value: Option<&Value>) -> String {
    let Some(value) = value else {
        return String::new();
    };
    if let Some(text) = value.as_str() {
        return text.to_owned();
    }
    let Some(items) = value.as_array() else {
        return value
            .get("text")
            .and_then(Value::as_str)
            .unwrap_or_default()
            .to_owned();
    };
    let mut parts = Vec::new();
    for item in items {
        match item.get("type").and_then(Value::as_str) {
            Some("text") => {
                if let Some(text) = item.get("text").and_then(Value::as_str) {
                    parts.push(text.to_owned());
                }
            }
            Some("thinking") => {
                if let Some(text) = item.get("thinking").and_then(Value::as_str) {
                    parts.push(text.to_owned());
                }
            }
            Some("image") => parts.push("[image]".to_owned()),
            _ => {}
        }
    }
    parts.join("\n")
}

fn tool_content_text(value: Option<&Value>) -> Option<String> {
    let items = value?.as_array()?;
    let mut parts = Vec::new();
    for item in items {
        if item.get("type").and_then(Value::as_str) == Some("content")
            && let Some(content) = item.get("content")
            && content.get("type").and_then(Value::as_str) == Some("text")
            && let Some(text) = content.get("text").and_then(Value::as_str)
        {
            parts.push(text.to_owned());
        }
    }
    (!parts.is_empty()).then(|| parts.join("\n"))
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
mod meta_run_tests {
    use super::*;
    use serde_json::json;

    fn record(run_id: &str) -> Value {
        json!({
            "run_id": run_id,
            "status": "completed",
            "from_seq": 1, "to_seq": 4,
            "from_event_id": "ev-1", "from_session_id": "s-1", "to_event_id": "ev-4",
            "event_count": 4, "session_count": 1,
            "started_at": "2026-01-01T00:00:00.000Z",
            "finished_at": "2026-01-01T00:00:02.000Z",
            "memory_ops": [
                { "op": "put", "id": "u", "scope": "project:p", "supersedes": ["old"],
                  "sources": [{ "event_id": "ev-2", "session_id": "s", "actor": "user",
                                "stated_at": "2026-01-01T00:00:01.000Z", "quote": "q" }] },
                { "op": "retire", "id": "old", "reason": "replaced" }
            ],
            "harness": "none", "test": "skipped", "shadow": "skipped", "promotion": "none"
        })
    }

    #[test]
    fn reads_the_records_newest_first_with_their_memory_ops() {
        let body = json!({ "events": [
            { "event_id": "e1", "seq": 1, "ts": "t1", "payload": record("meta-1-4") },
            { "event_id": "e2", "seq": 2, "ts": "t2", "payload": record("meta-5-9") },
        ]});
        let runs = parse_meta_runs(body.to_string().as_bytes()).expect("parses");
        assert_eq!(runs[0].run_id, "meta-5-9");
        assert_eq!(runs[0].event_id, "e2");
        assert!(matches!(
            &runs[1].memory_ops[0],
            MetaMemoryOp::Put { scope, sources, .. }
                if scope == "project:p" && sources[0].session_id == "s"
        ));
        assert!(matches!(
            &runs[1].memory_ops[1],
            MetaMemoryOp::Retire { .. }
        ));
    }

    #[test]
    fn a_record_that_breaks_the_contract_fails_the_read_by_name() {
        let mut broken = record("meta-5-9");
        broken.as_object_mut().unwrap().remove("session_count");
        let body = json!({ "events": [
            { "event_id": "e1", "seq": 1, "ts": "t1", "payload": record("meta-1-4") },
            { "event_id": "e2", "seq": 2, "ts": "t2", "payload": broken },
        ]});
        let error = parse_meta_runs(body.to_string().as_bytes()).unwrap_err();
        assert!(
            error.contains("e2") && error.contains("session_count"),
            "{error}"
        );
    }
}

#[cfg(test)]
mod meta_cursor_tests {
    use super::*;

    #[test]
    fn a_missing_cursor_is_a_state_not_an_error() {
        let body = br#"{"error":{"code":"cursor_not_found"}}"#.to_vec();
        assert_eq!(parse_meta_cursor(404, Ok(body)), MetaCursor::NotCreated);
    }

    #[test]
    fn reads_the_position() {
        let body = br#"{"cursor":{"name":"meta/global","seq":1124}}"#.to_vec();
        assert_eq!(parse_meta_cursor(200, Ok(body)), MetaCursor::At(1124));
    }

    #[test]
    fn a_body_without_a_cursor_is_reported() {
        let body = br#"{"error":{"code":"internal"}}"#.to_vec();
        assert!(matches!(
            parse_meta_cursor(500, Ok(body)),
            MetaCursor::Failed(_)
        ));
    }
}

#[cfg(test)]
mod ownership_tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn reads_the_hub_envelope() {
        let result = json!({
            "ownership": {
                "session_id": "s-1",
                "node_id": "win-main",
                "host_os": "windows",
                "generation": 3,
                "active": true,
                "released_at": null,
                "writer": { "client_id": "gui", "acquired_at": "2026-05-01T09:00:00.000Z" },
                "node_online": true
            }
        });
        let ownership = parse_ownership(&result).expect("envelope").expect("held");
        assert_eq!(ownership.generation, 3);
        assert_eq!(ownership.node_id, "win-main");
        assert!(ownership.node_online);
        assert_eq!(
            ownership
                .writer
                .as_ref()
                .map(|writer| writer.client_id.as_str()),
            Some("gui")
        );
    }

    #[test]
    fn a_bare_ownership_object_is_an_error_not_defaults() {
        let bare = json!({ "session_id": "s-1", "node_id": "win-main", "generation": 3 });
        assert!(parse_ownership(&bare).is_err());
    }

    #[test]
    fn a_null_ownership_means_nobody_holds_it() {
        assert!(matches!(
            parse_ownership(&json!({ "ownership": null })),
            Ok(None)
        ));
    }
}
#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[allow(dead_code)]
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
                generation: 1,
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
        data.apply_event(&e1, false);
        data.apply_event(&e2, false);
        data.apply_event(&e3, false);
        assert_eq!(data.items.len(), 3);
        assert!(matches!(data.items[0].kind, ItemKind::Thinking { .. }));
        assert!(matches!(data.items[1].kind, ItemKind::AssistantText { .. }));
        assert!(matches!(data.items[2].kind, ItemKind::Tool { .. }));
        assert_eq!(data.derived_title, None);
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
        data.apply_event(&call_ev, false);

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
        data.apply_event(&result_ev, false);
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
    fn first_user_message_becomes_the_title() {
        let mut data = SessionData::from_summary(SessionSummary::default());
        data.apply_event(
            &event(
                "user_message",
                json!({ "text": "日本語の最初の依頼", "steer": false }),
                "user",
            ),
            false,
        );
        assert_eq!(data.derived_title.as_deref(), Some("日本語の最初の依頼"));
        assert_eq!(data.display_title(), "日本語の最初の依頼");
    }

    #[test]
    fn available_commands_replace_the_menu_list() {
        let mut data = SessionData::from_summary(SessionSummary::default());
        data.apply_stream(&json!({
            "kind": "available_commands",
            "commands": [
                {
                    "name": "review",
                    "description": "Review a change",
                    "_meta": { "pi-nest/source": "prompt" }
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
            "kind": "available_commands",
            "commands": [{ "name": "only", "description": "" }]
        }));
        assert_eq!(data.commands.len(), 1);
        assert_eq!(data.commands[0].name, "only");
    }

    #[test]
    fn live_text_is_replaced_by_the_canonical_assistant_message() {
        let mut data = SessionData::from_summary(SessionSummary::default());
        data.apply_stream(&json!({
            "kind": "assistant_delta",
            "delta": "stream"
        }));
        assert_eq!(data.live_len(), 1);
        data.apply_event(
            &event("assistant_message", json!({ "text": "stream" }), "agent"),
            false,
        );
        assert_eq!(data.live_len(), 0);
        assert_eq!(data.items.len(), 1);
    }

    #[test]
    fn observer_note_and_permission_events_update_timeline_and_status() {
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
        data.apply_event(&perm_ev, false);
        assert!(!data.awaiting_approval());
        assert!(data.pending_permissions.is_empty());

        let mut note_ev = event(
            "observer_note",
            json!({
                "mode": "active",
                "delivered": "steer",
                "content": "関連メモリ: Unity ビルドターゲットは Android",
                "unit_ids": ["mem-1"],
                "evidence": []
            }),
            "observer",
        );
        note_ev.event_id = "ev-obs-1".to_owned();
        data.apply_event(&note_ev, false);
        assert_eq!(data.items.len(), 2);
        match &data.items[1].kind {
            ItemKind::Proxy { info } => {
                assert!(info.injected);
                assert_eq!(info.unit_ids, vec!["mem-1"]);
            }
            other => panic!("unexpected item: {other:?}"),
        }
    }

    #[test]
    fn a_blob_must_match_its_recorded_digest() {
        let sha256 = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad";
        assert!(blob_digest_matches(b"abc", sha256));
        assert!(!blob_digest_matches(b"abc", &sha256.to_uppercase()));
        assert!(!blob_digest_matches(b"abd", sha256));
        assert!(!blob_digest_matches(b"abc", ""));
    }
}
