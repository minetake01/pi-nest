//! Application state, protocol flow and polling.
//!
//! The Hub contract is frozen: history comes from HTTP `/api/events` first,
//! then `_hub/sessions.subscribe` with the last event id. Canonical events are
//! the transcript; `session/update` only drives a transient live overlay.

use std::collections::HashMap;
use std::path::{Path, PathBuf};
use std::time::{Duration, Instant};

use rune::{
    AppHandle, ClipboardContent, ClipboardImage, FileDialogOptions, TextEdit, Tray, Tx, Waker,
};
use serde_json::{Value, json};

use crate::config::{self, HubEndpoints, StartupConfig};

use crate::local_node::{LocalNodeHandle, LocalNodeStatus, NodeConfig};
use crate::model::{
    CanonicalEvent, MemoryRunCursor, NodeSummary, Project, SessionData, SessionSummary, short_id,
    truncate,
};
use crate::net::{NetEvent, NetHandle};
use crate::protocol;
use crate::run_mode::RunMode;
use crate::voice;

/// How many uneventful tool calls in a row are worth reading one by one.
const FOLD_FROM: usize = 6;
const PAGE_SIZE: usize = 500;
const SESSION_POLL: f64 = 3.0;
const NODE_POLL: f64 = 10.0;
const PROJECT_POLL: f64 = 60.0;
/// Ops state (Memory, Memory Runner runs) changes only when a run finishes, so it polls
/// far slower than the inbox.
const OPS_POLL: f64 = 30.0;

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Connection {
    Disconnected,
    Connecting,
    Initializing,
    Ready,
    Error(String),
}

/// Which of the three screens the window shows. The sidebar stays; the main
/// pane changes. Ops is not a session tab because nodes, Memory Runner runs and Memory
/// are not project-scoped, and the composer is not a dialog because a new
/// session begins with its first message, not with a form.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Screen {
    Session,
    Ops,
    Composer,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum SessionTab {
    Chat,
    Trajectory,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum OpsTab {
    Overview,
    Nodes,
    MemoryRunner,
    Memory,
}

/// The settings screen's sections, in the order the list shows them. A new
/// setting joins one of these, or adds a section; the list grows, not the page.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum SettingsSection {
    Connection,
    LocalNode,
    Models,
    Sidecar,
    Definitions,
    SessionMonitor,
    Auth,
    Display,
    Voice,
    Notifications,
    About,
}

impl SettingsSection {
    pub const ALL: [SettingsSection; 11] = [
        SettingsSection::Connection,
        SettingsSection::LocalNode,
        SettingsSection::Models,
        SettingsSection::Sidecar,
        SettingsSection::Definitions,
        SettingsSection::SessionMonitor,
        SettingsSection::Auth,
        SettingsSection::Display,
        SettingsSection::Voice,
        SettingsSection::Notifications,
        SettingsSection::About,
    ];

    pub fn title(self) -> &'static str {
        match self {
            SettingsSection::Connection => "接続",
            SettingsSection::LocalNode => "ローカルノード",
            SettingsSection::Models => "モデル",
            SettingsSection::Sidecar => "サイドカー",
            SettingsSection::Definitions => "スキルとMCP",
            SettingsSection::SessionMonitor => "セッション監視",
            SettingsSection::Auth => "プロバイダ認証",
            SettingsSection::Display => "表示",
            SettingsSection::Voice => "音声入力",
            SettingsSection::Notifications => "通知",
            SettingsSection::About => "情報",
        }
    }
}

/// What the ops inspector shows: the node a table row selected, the Memory Runner run
/// whose record the detail pane holds, or a Memory unit read in full.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum OpsSelection {
    Node(String),
    MemoryRun(String),
    MemoryUnit { scope: String, id: String },
}

/// What the trajectory shows. The default is everything: a lens that hides
/// rows must be a deliberate act, or a judgement disappears from review.
#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Lens {
    Abnormal,
    Intervene,
    Context,
    All,
}

impl Lens {
    pub fn title(self) -> &'static str {
        match self {
            Lens::Abnormal => "異常",
            Lens::Intervene => "介入",
            Lens::Context => "文脈",
            Lens::All => "すべて",
        }
    }
}

#[allow(dead_code)]
enum Pending {
    Initialize,
    Nodes,
    Sessions,
    Create,
    Subscribe {
        session_id: String,
    },
    Prompt {
        session_id: String,
        text: String,
    },
    Steering {
        session_id: String,
        text: String,
    },
    /// `nodes.models` for the open picker or the ops panel.
    NodeModels {
        node_id: String,
    },
    /// `nodes.set_defaults`.
    SetDefaults {
        node_id: String,
    },
    SidecarStatus,
    SidecarInstall,
    SidecarUpdate,
    SidecarOAuthStart,
    SidecarOAuthStatus,
    SidecarOAuthCallback,
    SidecarOAuthCancel,
    /// `sessions.set_config`; the response carries the full option set.
    SetConfigOption {
        session_id: String,
    },
    /// `sessions.set_title` from `/name`.
    SetTitle {
        session_id: String,
        title: String,
    },
    /// `sessions.cancel`.
    Cancel {
        session_id: String,
    },
    /// `permissions.respond`.
    PermissionRespond {
        session_id: String,
        request_id: String,
    },
}

struct PendingEntry {
    kind: Pending,
    sent: Instant,
    timeout: Option<Duration>,
}

#[derive(Clone)]
enum HttpPending {
    HistoryPage { session_id: String, load_token: u64 },
    Projects,
    Memory,
    MemoryRunCursor,
    MemoryRuns,
    MemoryRunChanges { run_id: String },
    HubInfo,
    Definitions,
    DefinitionMutation {
        notice: String,
    },
}

/// The applied Memory changes of one Memory Runner run, read on demand.
#[derive(Clone, Debug)]
pub enum MemoryChangesState {
    Loading,
    Loaded(Vec<crate::model::MemoryChange>),
    Failed(String),
}

struct HttpPendingEntry {
    kind: HttpPending,
    sent: Instant,
    timeout: Duration,
}

/// What the composer screen starts a session with. `project` selects an
/// existing project, `path` names a directory on the node, and `none` starts
/// unattached: the node mints a scratch workspace and the session can promote
/// itself into a project later.
#[derive(Clone, Debug, PartialEq, Eq)]
pub enum ComposerTarget {
    None,
    Project(String),
    Path,
}

pub struct NewSessionComposer {
    pub node_id: Option<String>,
    pub target: ComposerTarget,
    pub path_input: TextEdit,
    pub project_menu_open: bool,
    pub node_menu_open: bool,
    /// The model the first turn runs on, as `provider/id`; `None` follows the
    /// node's default. Every choice comes from the chosen node's own listing.
    pub model: Option<String>,
    pub model_menu_open: bool,
    pub error: Option<String>,
    pub creating: bool,
}

impl NewSessionComposer {
    pub fn unattached(node_id: Option<String>) -> Self {
        Self {
            node_id,
            target: ComposerTarget::None,
            path_input: TextEdit::new(""),
            project_menu_open: false,
            node_menu_open: false,
            model: None,
            model_menu_open: false,
            error: None,
            creating: false,
        }
    }
}

/// A file the composer carries into its next prompt. Text files enter the
/// prompt as Pi's `<file name="…">` block; images ride the prompt as image
/// blocks, exactly as Pi's own `@path` arguments do.
#[derive(Clone, Debug)]
pub enum AttachmentKind {
    Text(String),
    Image { data: String, mime_type: String },
}

#[derive(Clone, Debug)]
pub struct ComposerAttachment {
    pub path: String,
    pub name: String,
    pub kind: AttachmentKind,
}

/// The Hub's WebSocket payload limit is 16 MiB. A single attachment this large
/// is already past what a prompt should carry, so it is refused where picked.
const MAX_ATTACHMENT_BYTES: u64 = 8 * 1024 * 1024;

pub struct AppState {
    pub mode: RunMode,
    host: AppHandle<AppState>,
    pub tray: Option<Tray>,
    pub local_node: Option<LocalNodeHandle>,
    pub local_node_status: LocalNodeStatus,
    waker: Option<Waker>,
    started: bool,
    tray_signature: String,
    pub startup: StartupConfig,
    pub endpoints: Option<HubEndpoints>,
    pub connection: Connection,
    pub connect_error: Option<String>,
    pub show_settings: bool,
    /// The settings screen's section, and what is saved between launches.
    pub settings_section: SettingsSection,
    pub settings: config::Settings,
    pub settings_error: Option<String>,
    /// Voice input: the worker, what the screen shows, and the cloud key
    /// typed on this machine. The key itself lives in the OS credential store.
    pub voice: voice::VoiceHandle,
    pub voice_ui: voice::VoiceUi,
    pub voice_key: String,
    pub voice_key_warning: Option<String>,
    pub voice_key_input: TextEdit,
    pub voice_cloud_url_input: TextEdit,
    pub voice_cloud_model_input: TextEdit,
    pub voice_language_input: TextEdit,
    /// Session Monitor: the selected type's editable endpoint and model, plus
    /// the write-only key field. Saved keys stay in the OS credential store.
    pub session_monitor_llm_key: String,
    pub session_monitor_decision_key: String,
    pub session_monitor_key_warning: Option<String>,
    pub session_monitor_key_input: TextEdit,
    pub session_monitor_url_input: TextEdit,
    pub session_monitor_model_input: TextEdit,
    pub guard_allow_input: TextEdit,
    /// The local node's default-model chooser.
    pub defaults_model_combo: rune_kit::ComboboxState,
    /// The auth page's provider chooser.
    pub auth_provider_combo: rune_kit::ComboboxState,
    /// The CLIProxyAPI sidecar page: status, operations and login in flight.
    pub sidecar: crate::sidecar::SidecarUi,
    pub sidecar_redirect_input: TextEdit,
    /// Hub-managed skills and MCP servers, plus the small JSON editor used to
    /// add or replace one.
    pub definitions: crate::definitions::DefinitionsUi,
    pub definition_id_input: TextEdit,
    pub definition_json_input: TextEdit,
    /// The credential entry dialog's key field. Never saved, never logged.
    pub credential_input: TextEdit,
    /// The provider the credential dialog is entering a key for.
    pub credential_provider: Option<String>,
    pub hub_url_input: TextEdit,
    pub token_input: TextEdit,
    pub token_warning: Option<String>,
    token: String,
    ws_open: bool,
    net: NetHandle,
    next_id: u64,
    pending: HashMap<u64, PendingEntry>,
    pending_http: HashMap<u64, HttpPendingEntry>,
    sessions_inflight: bool,
    nodes_inflight: bool,
    projects_inflight: bool,
    pub nodes: Vec<NodeSummary>,
    pub sessions: Vec<SessionSummary>,
    pub projects: Vec<Project>,
    pub data: HashMap<String, SessionData>,
    pub selected: Option<String>,
    pub draft: TextEdit,
    /// Files waiting to go out with the next prompt, in the order added.
    pub attachments: Vec<ComposerAttachment>,
    /// How many images were pasted this run, so each gets its own name.
    pasted_images: u64,
    /// Which slash-command row the arrow keys have reached.
    pub slash_index: usize,
    /// The draft a dismissed slash menu was dismissed for: typing again brings
    /// the menu back, while the same text keeps it shut.
    slash_dismissed: Option<String>,
    pub composer_error: Option<String>,
    /// An informational answer to a built-in slash command, said in muted ink
    /// rather than the error colour.
    pub composer_notice: Option<String>,
    /// The session header's ⋯ menu.
    pub session_menu_open: bool,
    /// The sidebar's width; its right edge is a grip.
    pub sidebar_width: f32,
    sidebar_drag_base: f32,
    /// Which screen and which tab inside it.
    pub screen: Screen,
    pub session_tab: SessionTab,
    pub ops_tab: OpsTab,
    /// Show superseded and retired Memory entries in the ops Memory tab.
    pub ops_show_retired_memory: bool,
    /// The trajectory's lens and the row whose detail the inspector shows.
    pub lens: Lens,
    pub traj_selected: Option<String>,
    /// An event a link asked the trajectory to show, until its row exists.
    traj_target: Option<String>,
    /// The conversation column's width, so the reading measure is the reader's.
    pub chat_width: f32,
    chat_drag_base: f32,
    pub inbox_query: TextEdit,
    /// Projects folded shut in 最近, and turns folded shut in the trajectory.
    pub collapsed_projects: std::collections::HashSet<String>,
    pub collapsed_turns: std::collections::HashSet<u32>,
    /// Inspector blocks opened to their full length.
    expanded: std::collections::HashSet<String>,
    pub traj_query: TextEdit,
    /// What the ops inspector shows.
    pub ops_selected: Option<OpsSelection>,
    pub new_session: Option<NewSessionComposer>,
    pub last_error: Option<String>,
    /// Ops screen data, fetched when the screen opens and on the slow poll.
    pub memory: Vec<crate::model::MemoryScope>,
    pub memory_error: Option<String>,
    pub memory_runs: Vec<crate::model::MemoryRun>,
    /// Applied Memory changes per run, loaded when a run is selected.
    pub memory_run_changes: HashMap<String, MemoryChangesState>,
    /// Which Hub this is and since when, or why that is not known.
    pub hub_info: Result<crate::model::HubInfo, String>,
    /// Why the Memory Runner run history or cursor could not be read.
    pub memory_runner_error: Option<String>,
    pub memory_cursor: MemoryRunCursor,
    /// The node the ops inspector is showing.
    pub ops_node: Option<String>,
    memory_inflight: bool,
    memory_runs_inflight: bool,
    /// The flattened inbox, rebuilt when sessions, filter or search change.
    pub inbox: Vec<crate::model::InboxRow>,
    inbox_dirty: bool,
    /// The runtime's clock, for poll deadlines.
    pub now: f64,
    /// Unix seconds, for "how long ago" against recorded timestamps. A scene
    /// run (`--scene`, a fixture) freezes it at scene-build time so a snapshot
    /// does not drift; the runtime supplies None and the clock is read.
    frozen_wall_now: Option<f64>,
    next_sessions_poll: f64,
    next_nodes_poll: f64,
    next_projects_poll: f64,
    next_ops_poll: f64,
    auto_select: Option<String>,
    explicit_session_missing: bool,
    /// The session whose model picker is open, when one is.
    pub model_picker_open: Option<String>,
    /// The ops node whose model/auth panel is open.
    pub node_models_open: Option<String>,
    /// Each node's model listing, as last asked for.
    pub node_models: HashMap<String, crate::model::NodeModelsState>,
    /// The restart a settings change asked for, waiting for the operator to
    /// agree to kill the sessions running on the local node.
    pub restart_confirm: Option<String>,
    pub settled: bool,
}

impl AppState {
    pub fn new(
        startup: StartupConfig,
        mode: RunMode,
        host: AppHandle<AppState>,
        tray: Option<Tray>,
        tray_error: Option<String>,
    ) -> AppState {
        let hub_url = startup
            .hub_url
            .clone()
            .unwrap_or_else(|| "http://127.0.0.1:8080".to_owned());
        let endpoints = config::endpoints(&hub_url).ok();
        let token = startup.token.clone().unwrap_or_default();
        let show_settings = token.trim().is_empty();
        let voice_key = startup.voice_key.clone().unwrap_or_default();
        let voice_cloud_url_input = TextEdit::new(startup.settings.voice_cloud_url.clone());
        let voice_cloud_model_input = TextEdit::new(startup.settings.voice_cloud_model.clone());
        let voice_language_input =
            TextEdit::new(startup.settings.voice_language.clone().unwrap_or_default());
        let session_monitor_type = startup.settings.session_monitor_type;
        let session_monitor_url_input = TextEdit::new(
            startup
                .settings
                .session_monitor_base_url(session_monitor_type)
                .to_owned(),
        );
        let session_monitor_model_input = TextEdit::new(
            startup
                .settings
                .session_monitor_model(session_monitor_type)
                .to_owned(),
        );
        let local_node_status = if mode.verification {
            LocalNodeStatus::Disabled("検証モード".to_owned())
        } else if mode.no_local_node {
            LocalNodeStatus::Disabled("--no-local-node".to_owned())
        } else if !startup.settings.local_node {
            LocalNodeStatus::Disabled("設定でオフ".to_owned())
        } else {
            LocalNodeStatus::Waiting("起動待ち".to_owned())
        };
        AppState {
            mode,
            host,
            tray,
            local_node: None,
            local_node_status,
            waker: None,
            started: false,
            tray_signature: String::new(),
            hub_url_input: TextEdit::new(hub_url),
            token_input: TextEdit::new(token.clone()).secure(),
            token_warning: startup.token_store_warning.clone(),
            startup: startup.clone(),
            endpoints,
            connection: Connection::Disconnected,
            connect_error: None,
            show_settings,
            settings_section: SettingsSection::Connection,
            guard_allow_input: TextEdit::new(startup.guard_allow.clone().unwrap_or_default()),
            defaults_model_combo: rune_kit::ComboboxState::default(),
            auth_provider_combo: rune_kit::ComboboxState::default(),
            sidecar: crate::sidecar::SidecarUi::default(),
            sidecar_redirect_input: TextEdit::new(""),
            definitions: crate::definitions::DefinitionsUi::default(),
            definition_id_input: TextEdit::new(""),
            definition_json_input: TextEdit::new(""),
            credential_input: TextEdit::new("").secure(),
            credential_provider: None,
            settings: startup.settings.clone(),
            settings_error: None,
            voice: voice::VoiceHandle::new(),
            voice_ui: voice::VoiceUi::default(),
            voice_key,
            voice_key_warning: startup.voice_key_warning.clone(),
            voice_key_input: TextEdit::new("").secure(),
            voice_cloud_url_input,
            voice_cloud_model_input,
            voice_language_input,
            session_monitor_llm_key: startup.session_monitor_llm_key.clone().unwrap_or_default(),
            session_monitor_decision_key: startup
                .session_monitor_decision_key
                .clone()
                .unwrap_or_default(),
            session_monitor_key_warning: startup.session_monitor_key_warning.clone(),
            session_monitor_key_input: TextEdit::new("").secure(),
            session_monitor_url_input,
            session_monitor_model_input,
            token,
            ws_open: false,
            net: NetHandle::new(),
            next_id: 1,
            pending: HashMap::new(),
            pending_http: HashMap::new(),
            sessions_inflight: false,
            nodes_inflight: false,
            projects_inflight: false,
            nodes: Vec::new(),
            sessions: Vec::new(),
            projects: Vec::new(),
            data: HashMap::new(),
            selected: None,
            draft: TextEdit::new(""),
            attachments: Vec::new(),
            pasted_images: 0,
            slash_index: 0,
            slash_dismissed: None,
            composer_error: None,
            composer_notice: None,
            session_menu_open: false,
            sidebar_width: crate::tokens::measure::SIDEBAR,
            sidebar_drag_base: crate::tokens::measure::SIDEBAR,
            // With no session open the main pane is the composer itself, not
            // an empty shell; the first message creates the session.
            screen: Screen::Composer,
            session_tab: SessionTab::Chat,
            ops_tab: OpsTab::Overview,
            ops_show_retired_memory: false,
            lens: Lens::All,
            traj_selected: None,
            traj_target: None,
            chat_width: crate::tokens::measure::CHAT,
            chat_drag_base: crate::tokens::measure::CHAT,
            inbox_query: TextEdit::new(""),
            collapsed_projects: std::collections::HashSet::new(),
            collapsed_turns: std::collections::HashSet::new(),
            expanded: std::collections::HashSet::new(),
            traj_query: TextEdit::new(""),
            ops_selected: None,
            new_session: Some(NewSessionComposer::unattached(None)),
            last_error: tray_error,
            memory: Vec::new(),
            memory_error: None,
            memory_runs: Vec::new(),
            memory_run_changes: HashMap::new(),
            hub_info: Err("未取得".to_owned()),
            memory_runner_error: None,
            memory_cursor: MemoryRunCursor::Unknown,
            ops_node: None,
            memory_inflight: false,
            memory_runs_inflight: false,
            inbox: Vec::new(),
            inbox_dirty: true,
            now: 0.0,
            frozen_wall_now: None,
            next_sessions_poll: 0.0,
            next_nodes_poll: 0.0,
            next_projects_poll: 0.0,
            next_ops_poll: 0.0,
            auto_select: startup.session_id.clone(),
            explicit_session_missing: false,
            model_picker_open: None,
            node_models_open: None,
            node_models: HashMap::new(),
            restart_confirm: None,
            settled: false,
        }
    }

    /// The wall clock a person's "how long ago" reads. A scene freezes it at
    /// scene-build time; a live run reads the clock every poll.
    pub fn wall_now(&self) -> f64 {
        match self.frozen_wall_now {
            Some(frozen) => frozen,
            None => chrono::Utc::now().timestamp_millis() as f64 / 1000.0,
        }
    }

    /// A scene run freezes the wall clock (fixtures call this once).
    pub fn freeze_wall_now(&mut self, at: f64) {
        self.frozen_wall_now = Some(at);
    }

    pub fn setup(&mut self, waker: Waker) {
        self.net.set_waker(waker.clone());
        self.voice.set_waker(waker.clone());
        self.waker = Some(waker);
        if self.mode.verification {
            self.refresh_tray();
            return;
        }
        self.ensure_started();
    }

    /// Window creation runs once per native window, and `windowless` runs it
    /// not at all. Services therefore start here, once, not in `on_ready`.
    fn ensure_started(&mut self) {
        if self.started {
            return;
        }
        self.started = true;
        self.voice.start_worker();
        self.start_local_node();
        // A scene run holds its own state and never opens a connection; this
        // is the same gate a `--no-connect` run uses.
        if !self.frozen_wall_now.is_some() && !self.startup.no_connect {
            self.connect_now();
        }
        self.refresh_tray();
    }

    pub fn on_ready(&mut self, tx: &mut Tx) {
        if self.frozen_wall_now.is_some() || self.startup.no_connect {
            self.show_settings = false;
            tx.request_poll();
            return;
        }
        // Headless `--realtime` runs reach this hook for the Hub connection
        // only; the tray and local node remain disabled by the run mode.
        if !self.started {
            self.ensure_started();
        }
        tx.request_poll();
    }

    fn start_connection(&mut self, tx: &mut Tx) {
        if self.connect_now() {
            tx.wake_after(Duration::from_millis(250));
        }
    }

    fn connect_now(&mut self) -> bool {
        let hub_url = self.hub_url_input.text.trim().to_owned();
        let endpoints = match config::endpoints(&hub_url) {
            Ok(endpoints) => endpoints,
            Err(error) => {
                self.connect_error = Some(error);
                self.show_settings = true;
                return false;
            }
        };
        let token = if self.token_input.text.trim().is_empty() {
            self.token.clone()
        } else {
            self.token_input.text.trim().to_owned()
        };
        if token.trim().is_empty() {
            self.connect_error = Some("A Hub UI token is required.".to_owned());
            self.show_settings = true;
            self.connection = Connection::Disconnected;
            return false;
        }
        self.endpoints = Some(endpoints.clone());
        self.token = token.clone();
        self.connect_error = None;
        self.show_settings = false;
        self.connection = Connection::Connecting;
        self.ws_open = false;
        self.pending.clear();
        self.pending_http.clear();
        self.sessions_inflight = false;
        self.nodes_inflight = false;
        self.projects_inflight = false;
        for data in self.data.values_mut() {
            data.subscribed = false;
            data.subscribing = false;
            if data.loading {
                data.loading = false;
                data.load_token = data.load_token.wrapping_add(1);
            }
        }
        self.net.start(endpoints.ws_url, token);
        true
    }

    fn start_local_node(&mut self) {
        if !self.mode.local_node() || !self.settings.local_node {
            self.local_node_status = if self.mode.verification {
                LocalNodeStatus::Disabled("検証モード".to_owned())
            } else if self.mode.no_local_node {
                LocalNodeStatus::Disabled("--no-local-node".to_owned())
            } else {
                LocalNodeStatus::Disabled("設定でオフ".to_owned())
            };
            self.refresh_tray();
            return;
        }
        let Some(endpoints) = self.endpoints.clone() else {
            self.local_node_status = LocalNodeStatus::Waiting("Hub URL が不正".to_owned());
            self.refresh_tray();
            return;
        };
        let Some(waker) = self.waker.clone() else {
            self.local_node_status = LocalNodeStatus::Waiting("Waker 未設定".to_owned());
            self.refresh_tray();
            return;
        };
        match NodeConfig::build(&self.startup, &endpoints) {
            Ok(config) => {
                self.local_node = Some(LocalNodeHandle::start(config, waker));
                self.local_node_status = LocalNodeStatus::Starting;
            }
            Err(error) => {
                self.local_node_status = LocalNodeStatus::Waiting(error);
            }
        }
        self.refresh_tray();
    }

    pub fn restart_local_node(&mut self) {
        if !self.mode.local_node() || !self.settings.local_node {
            return;
        }
        let Some(endpoints) = self.endpoints.clone() else {
            self.local_node_status = LocalNodeStatus::Waiting("Hub URL が不正".to_owned());
            self.refresh_tray();
            return;
        };
        let config = match NodeConfig::build(&self.startup, &endpoints) {
            Ok(config) => config,
            Err(error) => {
                if let Some(node) = self.local_node.take() {
                    node.stop();
                }
                self.local_node_status = LocalNodeStatus::Waiting(error);
                self.refresh_tray();
                return;
            }
        };
        if let Some(node) = &self.local_node {
            // The supervisor keeps the config from its last start, so hand the
            // restarted child the settings on screen now.
            node.restart(config);
            self.local_node_status = LocalNodeStatus::Starting;
            self.refresh_tray();
            return;
        }
        self.start_local_node();
    }

    fn rebuild_local_node(&mut self) {
        if let Some(node) = self.local_node.take() {
            node.stop();
        }
        self.start_local_node();
    }

    fn refresh_tray(&mut self) {
        let signature = self.local_node_status.summary();
        if signature == self.tray_signature {
            return;
        }
        if let Some(tray) = &self.tray {
            tray.set_menu(crate::desktop::menu(&self.local_node_status));
            tray.set_tooltip(crate::desktop::tooltip(&self.local_node_status));
        }
        self.tray_signature = signature;
    }

    pub fn connect_from_settings(&mut self, tx: &mut Tx) {
        let hub_url = self.hub_url_input.text.trim().to_owned();
        let token = self.token_input.text.trim().to_owned();
        if token.is_empty() {
            self.connect_error = Some("A Hub UI token is required.".to_owned());
            return;
        }
        match config::store_token(&token) {
            Ok(()) => self.token_warning = None,
            Err(error) => self.token_warning = Some(error),
        }
        self.settings.hub_url = Some(hub_url);
        self.save_settings();
        self.token = token;
        self.start_connection(tx);
        self.rebuild_local_node();
    }

    pub fn forget_saved_token(&mut self) {
        match config::forget_token() {
            Ok(()) => {
                self.token.clear();
                self.token_input = TextEdit::new("").secure();
                self.token_warning = None;
            }
            Err(error) => self.token_warning = Some(error),
        }
    }

    pub fn open_settings(&mut self) {
        self.show_settings = true;
        self.connect_error = None;
        self.settings_error = None;
    }

    /// The settings close like any dialog, except while there is no token:
    /// then there is nothing behind them to go back to.
    pub fn close_settings(&mut self) {
        if !self.token.trim().is_empty() {
            self.show_settings = false;
        }
    }

    pub fn can_close_settings(&self) -> bool {
        !self.token.trim().is_empty()
    }

    pub fn set_settings_section(&mut self, section: SettingsSection) {
        self.settings_section = section;
        // Both pages show the local node's listing; opening one reads it
        // afresh so a key added from a terminal shows too.
        if matches!(
            section,
            SettingsSection::LocalNode | SettingsSection::Models | SettingsSection::Auth
        ) && self.ws_open
        {
            let node_id = self.local_node_id();
            self.request_node_models(node_id);
        }
    }

    fn save_settings(&mut self) {
        if !self.mode.persists_settings() {
            return;
        }
        self.settings_error = config::save_settings(&self.settings).err();
    }

    /// The request the worker needs for the settings currently on screen.
    fn voice_request(&self, local_model: Option<String>) -> voice::VoiceRequest {
        voice::VoiceRequest {
            engine: self.settings.voice_engine,
            local_model: local_model.unwrap_or_else(|| self.settings.voice_local_model.clone()),
            language: self.settings.voice_language.clone(),
            cloud_url: self.settings.voice_cloud_url.clone(),
            cloud_model: self.settings.voice_cloud_model.clone(),
            cloud_key: match self.settings.voice_engine {
                config::VoiceEngine::Cloud => self.voice_key.clone(),
                config::VoiceEngine::Local => String::new(),
            },
        }
    }

    pub fn open_voice_settings(&mut self) {
        self.show_settings = true;
        self.settings_section = SettingsSection::Voice;
    }

    pub fn set_voice_enabled(&mut self, on: bool) {
        self.settings.voice_enabled = on;
        self.save_settings();
        if !on && self.voice_ui.status == voice::Status::Recording {
            let _ = self.voice.cancel_recording();
            self.voice_ui.status = voice::Status::Idle;
        }
    }

    pub fn set_voice_engine(&mut self, engine: config::VoiceEngine) {
        self.settings.voice_engine = engine;
        self.voice_ui.error = None;
        self.save_settings();
    }

    pub fn set_voice_local_model(&mut self, id: String) {
        if voice::model(&id).is_none() {
            self.voice_ui.error = Some(format!("{id} は音声モデルではありません"));
            return;
        }
        self.settings.voice_local_model = id;
        self.voice_ui.error = None;
        self.save_settings();
    }

    pub fn apply_voice_language(&mut self) {
        let language = self.voice_language_input.text.trim().to_owned();
        self.settings.voice_language = Some(language).filter(|value| !value.is_empty());
        self.save_settings();
    }

    pub fn apply_voice_cloud(&mut self) {
        self.settings.voice_cloud_url = self.voice_cloud_url_input.text.trim().to_owned();
        self.settings.voice_cloud_model = self.voice_cloud_model_input.text.trim().to_owned();
        self.voice_ui.error = None;
        self.save_settings();
    }

    pub fn save_voice_key(&mut self) {
        let key = self.voice_key_input.text.trim().to_owned();
        if key.is_empty() {
            self.voice_ui.error = Some("API キーが空です".to_owned());
            return;
        }
        match config::store_voice_key(&key) {
            Ok(()) => {
                self.voice_key = key;
                self.voice_key_input = TextEdit::new("").secure();
                self.voice_key_warning = None;
                self.voice_ui.error = None;
            }
            Err(error) => {
                self.voice_key_warning = Some(error.clone());
                self.voice_ui.error = Some(error);
            }
        }
    }

    pub fn forget_voice_key(&mut self) {
        match config::forget_voice_key() {
            Ok(()) => {
                self.voice_key.clear();
                self.voice_key_input = TextEdit::new("").secure();
                self.voice_key_warning = None;
                self.voice_ui.error = None;
            }
            Err(error) => {
                self.voice_key_warning = Some(error.clone());
                self.voice_ui.error = Some(error);
            }
        }
    }

    /// The key saved for this type. The value only decides whether the screen
    /// says "保存済み"; it is never drawn.
    pub fn session_monitor_key(&self, kind: config::SessionMonitorType) -> &str {
        match kind {
            config::SessionMonitorType::Llm => &self.session_monitor_llm_key,
            config::SessionMonitorType::Decision => &self.session_monitor_decision_key,
        }
    }

    fn set_session_monitor_key_value(&mut self, kind: config::SessionMonitorType, key: String) {
        match kind {
            config::SessionMonitorType::Llm => self.session_monitor_llm_key = key,
            config::SessionMonitorType::Decision => self.session_monitor_decision_key = key,
        }
    }

    fn show_session_monitor_inputs(&mut self) {
        let kind = self.settings.session_monitor_type;
        self.session_monitor_url_input =
            TextEdit::new(self.settings.session_monitor_base_url(kind).to_owned());
        self.session_monitor_model_input =
            TextEdit::new(self.settings.session_monitor_model(kind).to_owned());
    }

    fn sync_session_monitor_startup(&mut self) {
        let llm_key = self.session_monitor_llm_key.trim().to_owned();
        let decision_key = self.session_monitor_decision_key.trim().to_owned();
        self.startup.settings = self.settings.clone();
        self.startup.session_monitor_llm_key = (!llm_key.is_empty()).then_some(llm_key);
        self.startup.session_monitor_decision_key =
            (!decision_key.is_empty()).then_some(decision_key);
    }

    /// Switching Session Monitor on applies the endpoint on screen after
    /// checking it can actually start; switching it off always goes through.
    pub fn set_session_monitor_enabled(&mut self, on: bool) {
        let kind = self.settings.session_monitor_type;
        if on {
            let base_url = self.session_monitor_url_input.text.trim().to_owned();
            let model = self.session_monitor_model_input.text.trim().to_owned();
            let key = self.session_monitor_key(kind).trim().to_owned();
            if let Err(error) = config::validate_session_monitor_connection(kind, &base_url, &model)
                .and_then(|()| config::validate_session_monitor_api_key(kind, Some(key.as_str())))
            {
                self.settings_error = Some(error);
                return;
            }
            self.settings
                .set_session_monitor_connection(kind, base_url, model);
        }
        self.settings.session_monitor_enabled = on;
        self.settings_error = None;
        self.save_settings();
        self.sync_session_monitor_startup();
        self.confirm_restart_with_running(if on {
            "セッション監視の有効化"
        } else {
            "セッション監視の無効化"
        });
    }

    /// The type decides which endpoint, model and key the node receives. While
    /// monitoring is on, the destination type must already be complete.
    pub fn set_session_monitor_type(&mut self, kind: config::SessionMonitorType) {
        if kind == self.settings.session_monitor_type {
            return;
        }
        if self.settings.session_monitor_enabled {
            let base_url = self
                .settings
                .session_monitor_base_url(kind)
                .trim()
                .to_owned();
            let model = self.settings.session_monitor_model(kind).trim().to_owned();
            let key = self.session_monitor_key(kind).trim().to_owned();
            if let Err(error) = config::validate_session_monitor_connection(kind, &base_url, &model)
                .and_then(|()| config::validate_session_monitor_api_key(kind, Some(key.as_str())))
            {
                self.settings_error = Some(error);
                return;
            }
        }
        self.settings.session_monitor_type = kind;
        self.settings_error = None;
        self.show_session_monitor_inputs();
        self.session_monitor_key_input = TextEdit::new("").secure();
        self.save_settings();
        self.sync_session_monitor_startup();
        self.confirm_restart_with_running("セッション監視のモデルタイプ変更");
    }

    pub fn apply_session_monitor_config(&mut self) {
        let kind = self.settings.session_monitor_type;
        let base_url = self.session_monitor_url_input.text.trim().to_owned();
        let model = self.session_monitor_model_input.text.trim().to_owned();
        let key = self.session_monitor_key(kind).trim().to_owned();
        let mut checked = config::validate_session_monitor_connection(kind, &base_url, &model);
        if checked.is_ok() && self.settings.session_monitor_enabled {
            checked = config::validate_session_monitor_api_key(kind, Some(key.as_str()));
        }
        if let Err(error) = checked {
            self.settings_error = Some(error);
            return;
        }
        self.settings
            .set_session_monitor_connection(kind, base_url, model);
        self.settings_error = None;
        self.save_settings();
        self.sync_session_monitor_startup();
        self.confirm_restart_with_running("セッション監視の接続先変更");
    }

    /// Keys only leave for the OS credential store; the in-memory copy exists
    /// to tell "保存済み" from "未設定" and to hand the value to a restarted node.
    pub fn save_session_monitor_key(&mut self) {
        let kind = self.settings.session_monitor_type;
        let key = self.session_monitor_key_input.text.trim().to_owned();
        if key.is_empty() {
            self.settings_error = Some(format!("{} の API キーを入力してください", kind.label()));
            return;
        }
        match config::store_session_monitor_key(kind, &key) {
            Ok(()) => {
                self.set_session_monitor_key_value(kind, key);
                self.session_monitor_key_input = TextEdit::new("").secure();
                self.session_monitor_key_warning = None;
                self.settings_error = None;
                self.sync_session_monitor_startup();
                self.confirm_restart_with_running("セッション監視の API キー保存");
            }
            Err(error) => {
                self.session_monitor_key_warning = Some(error.clone());
                self.settings_error = Some(error);
            }
        }
    }

    /// A type cannot stay enabled after its only key is gone, so deleting the
    /// active type's key also turns monitoring off before the restart.
    pub fn forget_session_monitor_key(&mut self) {
        let kind = self.settings.session_monitor_type;
        match config::forget_session_monitor_key(kind) {
            Ok(()) => {
                self.set_session_monitor_key_value(kind, String::new());
                self.session_monitor_key_input = TextEdit::new("").secure();
                self.session_monitor_key_warning = None;
                self.settings_error = None;
                self.settings.session_monitor_enabled = false;
                self.save_settings();
                self.sync_session_monitor_startup();
                self.confirm_restart_with_running("セッション監視の API キー削除");
            }
            Err(error) => {
                self.session_monitor_key_warning = Some(error.clone());
                self.settings_error = Some(error);
            }
        }
    }

    pub fn start_voice(&mut self) {
        if !self.settings.voice_enabled {
            return;
        }
        if self.voice_ui.status == voice::Status::Recording {
            let _ = self.voice.stop_recording();
            return;
        }
        if self.voice_ui.status.busy() {
            return;
        }
        let request = self.voice_request(None);
        if let Err(message) = voice::ready(&request) {
            self.voice_ui.error = Some(message);
            self.open_voice_settings();
            return;
        }
        match self.voice.start_recording(request) {
            Ok(()) => {
                self.voice_ui.status = voice::Status::Recording;
                self.voice_ui.started = self.now;
                self.voice_ui.elapsed = 0.0;
                self.voice_ui.error = None;
                self.voice_ui.notice = None;
            }
            Err(message) => self.voice_ui.error = Some(message),
        }
    }

    pub fn stop_voice(&mut self) {
        let _ = self.voice.stop_recording();
    }

    pub fn prepare_voice_model(&mut self, id: String) {
        if self.voice_ui.status.busy() {
            return;
        }
        let Some(model) = voice::model(&id) else {
            self.voice_ui.error = Some(format!("{id} は音声モデルではありません"));
            return;
        };
        if !voice::available(model) {
            self.voice_ui.error = Some(format!("{} はこの環境では使えません", model.name));
            return;
        }
        self.voice_ui.error = None;
        self.voice_ui.notice = None;
        self.set_voice_local_model(id.clone());
        self.voice_ui.status = voice::Status::Preparing;
        let request = self.voice_request(Some(id));
        if let Err(message) = self.voice.prepare(request) {
            self.voice_ui.status = voice::Status::Idle;
            self.voice_ui.error = Some(message);
        }
    }

    pub fn delete_voice_model(&mut self, id: String) {
        if let Err(message) = self.voice.remove(id) {
            self.voice_ui.error = Some(message);
        }
    }

    fn handle_voice_event(&mut self, event: voice::VoiceEvent) -> bool {
        match event {
            voice::VoiceEvent::Status(status) => {
                if status == voice::Status::Recording {
                    self.voice_ui.started = self.now;
                    self.voice_ui.elapsed = 0.0;
                    self.voice_ui.error = None;
                    self.voice_ui.notice = None;
                } else {
                    self.voice_ui.elapsed = 0.0;
                }
                self.voice_ui.status = status;
                true
            }
            voice::VoiceEvent::Transcript(text) => {
                self.voice_ui.error = None;
                if self.insert_transcript(&text) {
                    if self.voice_ui.notice.is_none() {
                        self.voice_ui.notice = Some("音声入力を挿入しました".to_owned());
                    }
                } else {
                    self.voice_ui.notice = Some("認識結果が空でした".to_owned());
                }
                true
            }
            voice::VoiceEvent::Error(message) => {
                self.voice_ui.setup.clear();
                self.voice_ui.error = Some(message);
                true
            }
            voice::VoiceEvent::Notice(message) => {
                self.voice_ui.notice = Some(message);
                true
            }
            voice::VoiceEvent::Download {
                key,
                received,
                total,
            } => {
                self.voice_ui
                    .downloads
                    .insert(key, voice::DownloadProgress { received, total });
                true
            }
            voice::VoiceEvent::DownloadDone(key) => {
                self.voice_ui.downloads.remove(&key);
                true
            }
            voice::VoiceEvent::DownloadError { key, message } => {
                self.voice_ui.downloads.remove(&key);
                self.voice_ui.setup.remove(&key);
                self.voice_ui.error = Some(message);
                true
            }
            voice::VoiceEvent::SetupLine { key, line } => {
                self.voice_ui.setup.insert(key, line);
                true
            }
            voice::VoiceEvent::SetupDone(key) => {
                self.voice_ui.setup.remove(&key);
                true
            }
            voice::VoiceEvent::Prepared(model) => {
                self.voice_ui.setup.remove(&model);
                self.voice_ui.notice = Some(format!("{model} を使う準備ができました"));
                true
            }
            voice::VoiceEvent::Removed(model) => {
                self.voice_ui.setup.remove(&model);
                self.voice_ui.notice = Some(format!("{model} を削除しました"));
                true
            }
        }
    }

    /// Put a finished transcript at the caret, with a separating space only
    /// where the surrounding text needs one.
    fn insert_transcript(&mut self, text: &str) -> bool {
        insert_at_caret(&mut self.draft, text)
    }

    /// Whether this app runs a pi-node of its own. Takes effect at once: the
    /// child starts or stops with the switch.
    pub fn set_local_node_enabled(&mut self, on: bool) {
        self.settings.local_node = on;
        self.save_settings();
        if on {
            self.rebuild_local_node();
        } else {
            if let Some(node) = self.local_node.take() {
                node.stop();
            }
            self.local_node_status = LocalNodeStatus::Disabled("設定でオフ".to_owned());
            self.refresh_tray();
        }
    }

    pub fn set_approval_mode(&mut self, mode: String) {
        self.startup.approval_mode = Some(mode);
        if let Err(error) = self.save_approval_policy() {
            self.settings_error = Some(error);
            return;
        }
        self.confirm_restart_with_running("承認モードの変更");
    }

    pub fn apply_guard_allow(&mut self) {
        let allow =
            Some(self.guard_allow_input.text.trim().to_owned()).filter(|value| !value.is_empty());
        self.startup.guard_allow = allow;
        if let Err(error) = self.save_approval_policy() {
            self.settings_error = Some(error);
            return;
        }
        self.confirm_restart_with_running("guard 許可一覧の変更");
    }

    fn save_approval_policy(&mut self) -> Result<(), String> {
        config::save_approval_policy(&self.startup.approval_mode, &self.startup.guard_allow)
    }

    /// A settings change needs a node restart. Sessions running on the local
    /// node die with it, so the person agrees first; with none, it is silent.
    fn confirm_restart_with_running(&mut self, reason: &str) {
        let running = self.local_node_running_sessions();
        if running == 0 {
            self.restart_local_node();
            return;
        }
        self.restart_confirm = Some(format!(
            "{reason}にはローカルノードの再起動が必要です。このノードで実行中のセッション {running} 件が強制終了されます。再起動しますか？"
        ));
    }

    /// Sessions the local node owns, from the last sessions poll.
    fn local_node_running_sessions(&self) -> usize {
        let node_id = self.local_node_id();
        self.sessions
            .iter()
            .filter(|session| session.node_id == node_id)
            .filter(|session| {
                self.data
                    .get(&session.session_id)
                    .map(|data| data.is_running())
                    .unwrap_or(false)
            })
            .count()
    }

    /// The operator agreed: kill the sessions and restart.
    pub fn confirm_restart(&mut self) {
        self.restart_confirm = None;
        self.restart_local_node();
    }

    pub fn cancel_restart(&mut self) {
        self.restart_confirm = None;
    }

    pub fn set_notify(&mut self, on: bool) {
        self.settings.notify = on;
        self.save_settings();
    }

    pub fn ws_ready(&self) -> bool {
        self.connection == Connection::Ready
    }

    pub fn poll(&mut self, now: f64, tx: &mut Tx) -> bool {
        // `now` is the runtime's clock, which starts with the window, so the
        // poll deadlines run on it; what a person reads ("12分", "稼働 3日")
        // is measured against records stamped on the wall clock, and needs it.
        self.now = now;
        let mut changed = false;

        for event in self.net.drain() {
            changed |= self.handle_net_event(event, tx);
        }
        for event in self.voice.drain() {
            changed |= self.handle_voice_event(event);
        }
        if self.voice_ui.status == voice::Status::Recording {
            self.voice_ui.elapsed = (now - self.voice_ui.started).max(0.0);
            tx.wake_after(Duration::from_millis(33));
        }
        let local_events = self
            .local_node
            .as_ref()
            .map(LocalNodeHandle::drain)
            .unwrap_or_default();
        if !local_events.is_empty() {
            for event in local_events {
                self.local_node_status = event.status;
            }
            self.refresh_tray();
            changed = true;
        }

        self.expire_requests();
        self.expire_http();
        if self.connection == Connection::Ready {
            self.settle_auto_select(tx);
        }
        changed |= self.settle_traj_target();

        if self.connection == Connection::Ready {
            if now >= self.next_sessions_poll && !self.sessions_inflight {
                self.request_sessions();
                self.next_sessions_poll = now + SESSION_POLL;
            }
            if now >= self.next_nodes_poll && !self.nodes_inflight {
                self.request_nodes();
                self.next_nodes_poll = now + NODE_POLL;
            }
            if now >= self.next_projects_poll && !self.projects_inflight {
                self.request_projects();
                self.next_projects_poll = now + PROJECT_POLL;
            }
            if self.screen == Screen::Ops && now >= self.next_ops_poll {
                self.request_ops();
                self.next_ops_poll = now + OPS_POLL;
            }
            if self.inbox_dirty {
                self.rebuild_inbox();
                changed = true;
            }
            let wait = (self.next_sessions_poll - now).clamp(0.05, SESSION_POLL);
            tx.wake_after(Duration::from_secs_f64(wait));
        }

        self.settled = self.is_settled();
        changed
    }

    pub fn is_settled(&self) -> bool {
        if self.frozen_wall_now.is_some() {
            return true;
        }
        if matches!(self.connection, Connection::Error(_)) {
            return true;
        }
        let Some(selected) = self.selected.as_deref() else {
            return self.connection == Connection::Ready && !self.auto_select.is_some();
        };
        self.data
            .get(selected)
            .is_some_and(|data| data.loaded && !data.loading)
    }

    fn handle_net_event(&mut self, event: NetEvent, tx: &mut Tx) -> bool {
        match event {
            NetEvent::WsOpen => {
                self.ws_open = true;
                self.connection = Connection::Initializing;
                self.send_initialize();
                true
            }
            NetEvent::WsClosed {
                reason,
                auth_failed,
            } => {
                self.ws_open = false;
                let kinds: Vec<Pending> =
                    self.pending.drain().map(|(_, entry)| entry.kind).collect();
                for kind in kinds {
                    self.fail_pending_disconnected(kind);
                }
                for data in self.data.values_mut() {
                    data.subscribed = false;
                    data.subscribing = false;
                }
                if auth_failed {
                    self.connection = Connection::Error(format!("認証に失敗しました: {reason}"));
                    self.show_settings = true;
                    self.connect_error = Some(
                        "Hub がこのトークンを拒否しました。hub:ui スコープのトークンを設定してください。"
                            .to_owned(),
                    );
                } else {
                    self.connection = Connection::Connecting;
                }
                tx.request_poll();
                true
            }
            NetEvent::WsMessage(value) => self.handle_ws_message(value, tx),
            NetEvent::WsInvalid(message) => {
                self.last_error = Some(message);
                true
            }
            NetEvent::Http { id, status, body } => self.handle_http(id, status, body, tx),
        }
    }

    fn handle_ws_message(&mut self, value: Value, tx: &mut Tx) -> bool {
        match protocol::parse_incoming(&value) {
            protocol::Incoming::Response { id, result } => {
                let Some(entry) = self.pending.remove(&id) else {
                    return false;
                };
                match result {
                    Ok(result) => self.handle_response(entry.kind, &result, tx),
                    Err(error) => self.handle_rpc_error(entry.kind, error, tx),
                }
            }
            protocol::Incoming::Notification { method, params } => {
                self.handle_notification(&method, &params, tx)
            }
            protocol::Incoming::Request { id, method, .. } => {
                let response = protocol::error_response(
                    id,
                    -32601,
                    &format!("この UI が扱わないメソッドです: {method}"),
                );
                let _ = self.net.send_ws(&response);
                false
            }
            protocol::Incoming::Invalid(message) => {
                self.last_error = Some(message);
                true
            }
        }
    }

    fn handle_response(&mut self, kind: Pending, result: &Value, tx: &mut Tx) -> bool {
        match kind {
            Pending::Initialize => {
                if !result.is_object() {
                    self.connection =
                        Connection::Error("Hub の initialize 応答が不正です".to_owned());
                    self.show_settings = true;
                    return true;
                }
                self.connection = Connection::Ready;
                // The requests below are the first poll for this connection;
                // schedule the next ones instead of firing them again in the
                // same tick after the first response lands.
                self.next_sessions_poll = self.now + SESSION_POLL;
                self.next_nodes_poll = self.now + NODE_POLL;
                self.next_projects_poll = self.now + PROJECT_POLL;
                self.request_nodes();
                self.request_sessions();
                self.request_projects();
                if let Some(session_id) = self.selected.clone() {
                    self.ensure_loaded(&session_id);
                }
                true
            }
            Pending::Nodes => {
                self.nodes_inflight = false;
                match result.get("nodes").and_then(Value::as_array) {
                    Some(nodes) => {
                        self.nodes = nodes
                            .iter()
                            .filter_map(|node| serde_json::from_value(node.clone()).ok())
                            .collect();
                        self.reconcile_composer_node();
                        true
                    }
                    None => {
                        self.last_error = Some("nodes.list returned no nodes".to_owned());
                        true
                    }
                }
            }
            Pending::Sessions => {
                self.sessions_inflight = false;
                match result.get("sessions").and_then(Value::as_array) {
                    Some(sessions) => {
                        let summaries: Vec<SessionSummary> = sessions
                            .iter()
                            .filter_map(|session| serde_json::from_value(session.clone()).ok())
                            .collect();
                        self.merge_sessions(summaries);
                        true
                    }
                    None => {
                        self.last_error = Some("sessions.list returned no sessions".to_owned());
                        true
                    }
                }
            }
            Pending::Create => {
                let Some(session_id) = result.get("session_id").and_then(Value::as_str) else {
                    if let Some(dialog) = self.new_session.as_mut() {
                        dialog.creating = false;
                        dialog.error = Some("Hub が session_id を返しませんでした".to_owned());
                    }
                    return true;
                };
                self.finish_create_session(session_id.to_owned(), tx);
                if let Some(data) = self.data.get_mut(session_id) {
                    data.apply_commands(result.get("available_commands"));
                    data.apply_config_options(result.get("config_options"));
                }
                true
            }
            Pending::Subscribe { session_id } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.subscribing = false;
                    data.subscribed = true;
                }
                false
            }
            Pending::Prompt { session_id, text } => {
                let stop_reason = result
                    .get("stop_reason")
                    .and_then(Value::as_str)
                    .unwrap_or("end_turn")
                    .to_owned();
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.pending_prompt = None;
                    data.remove_pending_user(&text, false);
                    data.finish_turn();
                }
                // A turn that stopped for a reason the person did not choose is
                // said next to the composer, where the next instruction goes.
                self.composer_error = match stop_reason.as_str() {
                    "cancelled" => Some("ターンをキャンセルしました".to_owned()),
                    "max_tokens" => Some("トークン上限でターンが終了しました".to_owned()),
                    "refusal" => Some("モデルがこのターンを拒否しました".to_owned()),
                    _ => None,
                };
                self.sessions_inflight = false;
                self.next_sessions_poll = self.now;
                true
            }
            Pending::Steering { session_id, .. } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.pending_steer = None;
                }
                true
            }
            Pending::NodeModels { node_id } => {
                let state = match crate::model::parse_nodes_models(result) {
                    Ok(listing) => crate::model::NodeModelsState::Loaded(listing),
                    Err(error) => crate::model::NodeModelsState::Failed(error),
                };
                self.node_models.insert(node_id, state);
                true
            }
            Pending::SetDefaults { node_id } => {
                self.settings_error = None;
                self.request_node_models(node_id);
                true
            }
            Pending::SidecarStatus => {
                self.apply_sidecar_status(result);
                true
            }
            Pending::SidecarInstall => {
                self.apply_sidecar_status(result);
                self.sidecar.notice = Some("インストールが完了しました".to_owned());
                true
            }
            Pending::SidecarUpdate => {
                self.apply_sidecar_status(result);
                self.sidecar.notice = Some("更新が完了しました".to_owned());
                true
            }
            Pending::SidecarOAuthStart => {
                self.sidecar.oauth_busy = false;
                let url = result
                    .get("url")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                let state = result
                    .get("state")
                    .and_then(Value::as_str)
                    .unwrap_or_default()
                    .to_owned();
                if url.is_empty() {
                    self.sidecar.error = Some("認証 URL が返りませんでした".to_owned());
                } else {
                    self.sidecar.oauth_url = Some(url);
                    self.sidecar.oauth_state = Some(state);
                    self.sidecar.oauth_message = Some(
                        "ブラウザで認証を完了し、遷移先の URL を貼り付けてください".to_owned(),
                    );
                }
                true
            }
            Pending::SidecarOAuthStatus => {
                self.sidecar.oauth_busy = false;
                self.sidecar.oauth_message = Some(Self::oauth_summary(result));
                true
            }
            Pending::SidecarOAuthCallback => {
                self.sidecar.oauth_busy = false;
                self.sidecar.oauth_message = Some(Self::oauth_summary(result));
                true
            }
            Pending::SidecarOAuthCancel => {
                self.sidecar.clear_login();
                self.sidecar.notice = Some("ログインをキャンセルしました".to_owned());
                true
            }
            Pending::SetConfigOption { session_id } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.apply_config_options(result.get("config_options"));
                }
                self.composer_error = None;
                true
            }
            Pending::SetTitle { session_id, title } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.summary.title = Some(title.clone());
                }
                if let Some(summary) = self
                    .sessions
                    .iter_mut()
                    .find(|summary| summary.session_id == session_id)
                {
                    summary.title = Some(title);
                }
                self.mark_inbox_dirty();
                self.composer_error = None;
                self.sync_title(tx);
                true
            }
            Pending::Cancel { .. } => {
                self.composer_error = None;
                true
            }
            Pending::PermissionRespond {
                session_id,
                request_id,
            } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.clear_permission(&request_id);
                }
                self.mark_inbox_dirty();
                true
            }
        }
    }

    fn handle_rpc_error(&mut self, kind: Pending, error: protocol::RpcError, tx: &mut Tx) -> bool {
        let message = error.message.clone();
        if error.is_auth() {
            self.connection =
                Connection::Error("トークンに hub:ui スコープがありません".to_owned());
            self.show_settings = true;
            self.connect_error = Some(message);
            return true;
        }
        match kind {
            Pending::Nodes => {
                self.nodes_inflight = false;
                self.last_error = Some(format!("nodes.list: {message}"));
            }
            Pending::Sessions => {
                self.sessions_inflight = false;
                self.last_error = Some(format!("sessions.list: {message}"));
            }
            Pending::Create => {
                if let Some(dialog) = self.new_session.as_mut() {
                    dialog.creating = false;
                    dialog.error = Some(message);
                }
            }
            Pending::Subscribe { session_id } => {
                if error.code == -32017 {
                    if let Some(data) = self.data.get_mut(&session_id) {
                        data.subscribing = false;
                        data.subscribed = true;
                    }
                } else if let Some(data) = self.data.get_mut(&session_id) {
                    data.subscribing = false;
                    data.error = Some(format!("購読できませんでした: {message}"));
                }
            }
            Pending::Prompt { session_id, text } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.pending_prompt = None;
                    data.remove_pending_user(&text, false);
                    data.running = false;
                    data.summary.status = if data.awaiting_approval() {
                        "awaiting_approval".to_owned()
                    } else {
                        "idle".to_owned()
                    };
                }
                match error.code {
                    -32010 => {
                        if let Some(data) = self.data.get_mut(&session_id) {
                            data.running = true;
                        }
                        self.composer_error = Some(
                            "別のクライアントがこのセッションを実行中です。介入として送れます。"
                                .to_owned(),
                        );
                    }
                    -32002 | -32011 => {
                        self.composer_error = Some(format!(
                            "このセッションを実行しているノードに接続できません: {message}"
                        ));
                    }
                    _ => {
                        self.composer_error = Some(message.clone());
                        self.restore_draft(&text);
                    }
                }
                let _ = tx;
            }
            Pending::Steering { session_id, text } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.pending_steer = None;
                    data.remove_pending_user(&text, true);
                    data.running = true;
                }
                self.composer_error = Some(format!("介入を送れませんでした: {message}"));
                self.restore_draft(&text);
            }
            Pending::Initialize => {
                self.connection = Connection::Error(message.clone());
                self.show_settings = true;
                self.connect_error = Some(message);
            }
            Pending::NodeModels { node_id } => {
                self.node_models
                    .insert(node_id, crate::model::NodeModelsState::Failed(message));
            }
            Pending::SetDefaults { .. } => {
                self.settings_error = Some(format!("既定モデルを保存できませんでした: {message}"));
            }
            Pending::SidecarStatus | Pending::SidecarInstall | Pending::SidecarUpdate => {
                self.sidecar.loading = false;
                self.sidecar.error = Some(message.clone());
            }
            Pending::SidecarOAuthStart
            | Pending::SidecarOAuthStatus
            | Pending::SidecarOAuthCallback
            | Pending::SidecarOAuthCancel => {
                self.sidecar.oauth_busy = false;
                self.sidecar.error = Some(message.clone());
            }
            Pending::SetConfigOption { session_id } => {
                self.composer_error = Some(format!("設定を変えられませんでした: {message}"));
                let _ = session_id;
            }
            Pending::SetTitle { .. } => {
                self.composer_error =
                    Some(format!("セッション名を変えられませんでした: {message}"));
            }
            Pending::Cancel { .. } => {
                self.composer_error = Some(format!("キャンセルできませんでした: {message}"));
            }
            Pending::PermissionRespond { .. } => {
                self.composer_error = Some(format!("承認応答に失敗しました: {message}"));
            }
        }
        true
    }

    fn fail_pending_disconnected(&mut self, kind: Pending) {
        match kind {
            Pending::Prompt { session_id, .. } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.pending_prompt = None;
                    // The Hub may still be running the turn. Do not assume it
                    // failed; the next sessions poll will reconcile.
                    data.running = true;
                }
            }
            Pending::Steering { session_id, text } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.pending_steer = None;
                    data.remove_pending_user(&text, true);
                }
                self.restore_draft(&text);
            }
            Pending::NodeModels { node_id } => {
                self.node_models.insert(
                    node_id,
                    crate::model::NodeModelsState::Failed(
                        "モデル一覧の取得中に Hub との接続が切れました".to_owned(),
                    ),
                );
            }
            Pending::SetDefaults { .. } => {
                self.settings_error =
                    Some("既定モデルの保存中に Hub との接続が切れました".to_owned());
            }
            Pending::SidecarStatus | Pending::SidecarInstall | Pending::SidecarUpdate => {
                self.sidecar.loading = false;
                self.sidecar.error = Some("Hub との接続が切れました".to_owned());
            }
            Pending::SidecarOAuthStart
            | Pending::SidecarOAuthStatus
            | Pending::SidecarOAuthCallback
            | Pending::SidecarOAuthCancel => {
                self.sidecar.oauth_busy = false;
                self.sidecar.error = Some("Hub との接続が切れました".to_owned());
            }
            _ => {}
        }
    }

    fn handle_notification(&mut self, method: &str, params: &Value, tx: &mut Tx) -> bool {
        match method {
            protocol::HUB_EVENT => {
                let Some(event_value) = params.get("event") else {
                    return false;
                };
                let Ok(event) = serde_json::from_value::<CanonicalEvent>(event_value.clone())
                else {
                    self.last_error = Some("hub.event の payload が不正です".to_owned());
                    return true;
                };
                self.apply_event(event, tx)
            }
            protocol::HUB_NODES_CHANGED => {
                if let Some(nodes) = params.get("nodes").and_then(Value::as_array) {
                    self.nodes = nodes
                        .iter()
                        .filter_map(|node| serde_json::from_value(node.clone()).ok())
                        .collect();
                    self.reconcile_composer_node();
                }
                true
            }
            protocol::SESSION_STREAM => {
                let Some(session_id) = params.get("session_id").and_then(Value::as_str) else {
                    return false;
                };
                let data = self.ensure_data(session_id);
                data.apply_stream(params);
                true
            }
            protocol::SESSION_PERMISSION_REQUESTED => {
                let Some(session_id) = params.get("session_id").and_then(Value::as_str) else {
                    return false;
                };
                let title = params
                    .get("title")
                    .and_then(Value::as_str)
                    .unwrap_or("コマンドの承認が必要です")
                    .to_owned();
                let data = self.ensure_data(session_id);
                data.apply_permission_requested(params);
                self.notify_needs_human(session_id, &title);
                self.mark_inbox_dirty();
                true
            }
            _ => false,
        }
    }

    fn apply_event(&mut self, event: CanonicalEvent, tx: &mut Tx) -> bool {
        let session_id = event.session_id.clone();
        let data = self.ensure_data(&session_id);
        data.apply_event(&event);
        self.mark_inbox_dirty();
        if self.selected.as_deref() == Some(session_id.as_str()) {
            self.sync_title(tx);
        }
        true
    }

    fn ensure_data(&mut self, session_id: &str) -> &mut SessionData {
        if !self.data.contains_key(session_id) {
            let summary = self
                .sessions
                .iter()
                .find(|summary| summary.session_id == session_id)
                .cloned()
                .unwrap_or_else(|| SessionSummary {
                    session_id: session_id.to_owned(),
                    ..Default::default()
                });
            self.data
                .insert(session_id.to_owned(), SessionData::from_summary(summary));
        }
        self.data.get_mut(session_id).expect("inserted above")
    }

    fn merge_sessions(&mut self, sessions: Vec<SessionSummary>) {
        // A session the GUI has not opened still waits for a person: the poll
        // is the only place that sees it turn, and a notification is how it
        // reaches someone who is not looking at the window.
        // The first poll after a connect is a baseline, not news: every session
        // already waiting would otherwise arrive as a burst of toasts.
        let first_poll = self.sessions.is_empty();
        let mut newly_waiting: Vec<(String, String)> = Vec::new();
        if !first_poll {
            for summary in &sessions {
                if !summary.awaiting_approval() {
                    continue;
                }
                let known_waiting = self
                    .sessions
                    .iter()
                    .find(|known| known.session_id == summary.session_id)
                    .map(|known| known.awaiting_approval())
                    .unwrap_or(false);
                let announced = self
                    .data
                    .get(&summary.session_id)
                    .map(|data| data.awaiting_approval())
                    .unwrap_or(false);
                if !known_waiting && !announced {
                    newly_waiting.push((summary.session_id.clone(), String::new()));
                }
            }
        }
        for (session_id, hint) in newly_waiting {
            let summary = sessions
                .iter()
                .find(|summary| summary.session_id == session_id)
                .map(|summary| summary.title.clone().unwrap_or_default())
                .unwrap_or(hint);
            self.notify_needs_human(&session_id, &summary);
        }
        for summary in &sessions {
            if let Some(data) = self.data.get_mut(&summary.session_id) {
                data.apply_summary(summary.clone());
            } else {
                self.data.insert(
                    summary.session_id.clone(),
                    SessionData::from_summary(summary.clone()),
                );
            }
        }
        self.sessions = sessions;
        if self.selected.is_none() {
            if let Some(wanted) = self.auto_select.take() {
                if self.sessions.iter().any(|s| s.session_id == wanted) {
                    self.auto_select = Some(wanted);
                } else if !self.explicit_session_missing {
                    self.explicit_session_missing = true;
                    if self.startup.session_requested {
                        self.last_error =
                            Some(format!("指定されたセッション {wanted} は Hub にありません"));
                    } else {
                        self.settings.session_id = None;
                        self.save_settings();
                    }
                    if let Some(first) = self.sessions.first() {
                        self.auto_select = Some(first.session_id.clone());
                    }
                }
            } else if let Some(first) = self.sessions.first() {
                self.auto_select = Some(first.session_id.clone());
            }
        }
        self.mark_inbox_dirty();
    }

    fn settle_auto_select(&mut self, tx: &mut Tx) {
        if self.selected.is_some() || self.connection != Connection::Ready {
            return;
        }
        let Some(id) = self.auto_select.clone() else {
            return;
        };
        // Wait for the first sessions.list; selecting against an empty summary
        // would start history with the wrong cwd/node and race the connection.
        if !self.sessions.iter().any(|session| session.session_id == id) {
            return;
        }
        self.auto_select = None;
        self.select_session(id, tx);
    }

    pub fn select_session(&mut self, session_id: String, tx: &mut Tx) {
        self.selected = Some(session_id.clone());
        self.screen = Screen::Session;
        self.traj_selected = None;
        self.traj_target = None;
        self.composer_error = None;
        self.mark_inbox_dirty();
        self.ensure_data(&session_id);
        self.sync_title(tx);
        // The session reopens on the next launch; a scene run leaves the
        // person's own file alone.
        if self.frozen_wall_now.is_none() {
            self.settings.session_id = Some(session_id.clone());
            self.save_settings();
        }
        self.ensure_loaded(&session_id);
        self.draft.focused = true;
        self.session_menu_open = false;
        // Another session replaces the page; nothing in it is arriving.
        tx.instant();
        tx.request_poll();
    }

    fn sync_title(&mut self, tx: &mut Tx) {
        let title = self
            .selected
            .as_deref()
            .and_then(|id| self.data.get(id))
            .map(|data| data.display_title())
            .unwrap_or_else(|| "PiNest".to_owned());
        tx.set_title(if title == "PiNest" {
            "PiNest".to_owned()
        } else {
            format!("PiNest — {title}")
        });
    }

    fn ensure_loaded(&mut self, session_id: &str) {
        let Some(data) = self.data.get_mut(session_id) else {
            return;
        };
        if data.loaded || data.loading {
            if data.loaded && !data.subscribed && !data.subscribing {
                let cursor = data.last_event_id.clone();
                self.ensure_subscribed(session_id, cursor);
            }
            return;
        }
        let Some(endpoints) = self.endpoints.clone() else {
            data.error = Some("Hub URL が設定されていません".to_owned());
            return;
        };
        if self.token.trim().is_empty() {
            data.error = Some("Hub トークンが設定されていません".to_owned());
            return;
        }
        data.loading = true;
        data.error = None;
        data.live.clear();
        data.load_token = data.load_token.wrapping_add(1);
        let load_token = data.load_token;
        self.request_history_page(session_id, load_token, None, &endpoints);
    }

    fn request_history_page(
        &mut self,
        session_id: &str,
        load_token: u64,
        after: Option<String>,
        endpoints: &HubEndpoints,
    ) {
        let mut url = match url::Url::parse(&endpoints.http("/api/events")) {
            Ok(url) => url,
            Err(error) => {
                if let Some(data) = self.data.get_mut(session_id) {
                    data.loading = false;
                    data.error = Some(format!("Hub URL が不正です: {error}"));
                }
                return;
            }
        };
        {
            let mut query = url.query_pairs_mut();
            query.append_pair("session_id", session_id);
            query.append_pair("limit", &PAGE_SIZE.to_string());
            if let Some(after) = after.as_deref() {
                query.append_pair("after_event_id", after);
            }
        }
        self.send_http(
            url.to_string(),
            HttpPending::HistoryPage {
                session_id: session_id.to_owned(),
                load_token,
            },
            Duration::from_secs(60),
        );
    }

    fn ensure_subscribed(&mut self, session_id: &str, after: Option<String>) {
        if !self.ws_ready() {
            return;
        }
        let Some(data) = self.data.get_mut(session_id) else {
            return;
        };
        if data.subscribed || data.subscribing {
            return;
        }
        data.subscribing = true;
        let mut params = json!({ "session_id": session_id });
        if let Some(after) = after {
            params["after_event_id"] = Value::String(after);
        }
        let id = self.send_request(
            protocol::SESSIONS_SUBSCRIBE,
            params,
            Pending::Subscribe {
                session_id: session_id.to_owned(),
            },
            Some(Duration::from_secs(180)),
        );
        if id.is_none()
            && let Some(data) = self.data.get_mut(session_id)
        {
            data.subscribing = false;
        }
    }

    fn request_nodes(&mut self) {
        if self.nodes_inflight {
            return;
        }
        self.nodes_inflight = true;
        let id = self.send_request(
            protocol::NODES_LIST,
            json!({}),
            Pending::Nodes,
            Some(Duration::from_secs(15)),
        );
        if id.is_none() {
            self.nodes_inflight = false;
        }
    }

    fn request_sessions(&mut self) {
        if self.sessions_inflight {
            return;
        }
        self.sessions_inflight = true;
        let id = self.send_request(
            protocol::SESSIONS_LIST,
            json!({ "limit": 1000 }),
            Pending::Sessions,
            Some(Duration::from_secs(15)),
        );
        if id.is_none() {
            self.sessions_inflight = false;
        }
    }

    fn request_projects(&mut self) {
        if self.projects_inflight {
            return;
        }
        let Some(endpoints) = self.endpoints.clone() else {
            return;
        };
        if self.token.trim().is_empty() {
            return;
        }
        self.projects_inflight = true;
        if self
            .send_http(
                endpoints.http("/api/projects"),
                HttpPending::Projects,
                Duration::from_secs(30),
            )
            .is_none()
        {
            self.projects_inflight = false;
        }
    }

    fn send_initialize(&mut self) {
        let params = json!({
            "client_name": "PiNest",
            "client_version": env!("CARGO_PKG_VERSION")
        });
        if self
            .send_request(
                protocol::HUB_HELLO,
                params,
                Pending::Initialize,
                Some(Duration::from_secs(15)),
            )
            .is_none()
        {
            self.connection = Connection::Error("hub.hello を送れませんでした".to_owned());
            self.show_settings = true;
            self.connect_error = Some("hub.hello の前に WebSocket が閉じました".to_owned());
        }
    }

    fn send_request(
        &mut self,
        method: &str,
        params: Value,
        kind: Pending,
        timeout: Option<Duration>,
    ) -> Option<u64> {
        if !self.ws_open {
            self.last_error = Some(format!("{method}: WebSocket が未接続です"));
            return None;
        }
        let id = self.next_id;
        self.next_id = self.next_id.wrapping_add(1);
        self.pending.insert(
            id,
            PendingEntry {
                kind,
                sent: Instant::now(),
                timeout,
            },
        );
        let request = protocol::request(id, method, Some(params));
        if let Err(error) = self.net.send_ws(&request) {
            self.pending.remove(&id);
            self.last_error = Some(format!("{method}: {error}"));
            return None;
        }
        Some(id)
    }

    /// The HTTP counterpart of `send_request`: one place that mints the id,
    /// registers the pending entry, and unwinds it when the send fails. The
    /// caller decides what a failure means by handling `None`.
    fn send_http(&mut self, url: String, kind: HttpPending, timeout: Duration) -> Option<u64> {
        let id = self.next_id;
        self.next_id = self.next_id.wrapping_add(1);
        self.pending_http.insert(
            id,
            HttpPendingEntry {
                kind: kind.clone(),
                sent: Instant::now(),
                timeout,
            },
        );
        if let Err(error) = self.net.http_get(id, url, self.token.clone()) {
            self.pending_http.remove(&id);
            self.handle_http_send_failure(&kind, error);
            return None;
        }
        Some(id)
    }

    /// The failure each HTTP read reports, in the place that read's answer
    /// would have landed. Matches the per-kind timeout handling.
    fn handle_http_send_failure(&mut self, kind: &HttpPending, error: String) {
        match kind {
            HttpPending::HistoryPage { session_id, .. } => {
                if let Some(data) = self.data.get_mut(session_id.as_str()) {
                    data.loading = false;
                    data.error = Some(error);
                }
            }
            HttpPending::Projects => {
                self.projects_inflight = false;
                self.last_error = Some(error);
            }
            HttpPending::Memory => {
                self.memory_inflight = false;
                self.memory_error = Some(error);
            }
            HttpPending::MemoryRunCursor => {
                self.memory_cursor = MemoryRunCursor::Failed(error);
            }
            HttpPending::MemoryRuns => {
                self.memory_runs_inflight = false;
                self.memory_runner_error = Some(error);
            }
            HttpPending::MemoryRunChanges { run_id } => {
                self.memory_run_changes
                    .insert(run_id.clone(), MemoryChangesState::Failed(error));
            }
            HttpPending::HubInfo => {
                self.hub_info = Err(error);
            }
            HttpPending::Definitions | HttpPending::DefinitionMutation { .. } => {
                self.definitions.loading = false;
                self.definitions.error = Some(error);
            }
        }
    }

    fn expire_requests(&mut self) {
        let expired: Vec<u64> = self
            .pending
            .iter()
            .filter(|(_, entry)| {
                entry
                    .timeout
                    .is_some_and(|timeout| entry.sent.elapsed() > timeout)
            })
            .map(|(id, _)| *id)
            .collect();
        for id in expired {
            if let Some(entry) = self.pending.remove(&id) {
                self.timeout_pending(entry.kind);
            }
        }
    }

    fn expire_http(&mut self) {
        let expired: Vec<u64> = self
            .pending_http
            .iter()
            .filter(|(_, entry)| entry.sent.elapsed() > entry.timeout)
            .map(|(id, _)| *id)
            .collect();
        for id in expired {
            let Some(entry) = self.pending_http.remove(&id) else {
                continue;
            };
            match entry.kind {
                HttpPending::HistoryPage { session_id, .. } => {
                    if let Some(data) = self.data.get_mut(&session_id) {
                        data.loading = false;
                        data.error = Some("履歴の取得がタイムアウトしました".to_owned());
                    }
                }
                HttpPending::Projects => {
                    self.projects_inflight = false;
                    self.last_error =
                        Some("プロジェクト一覧の取得がタイムアウトしました".to_owned());
                }
                HttpPending::Memory => {
                    self.memory_inflight = false;
                    self.memory_error = Some("メモリの取得がタイムアウトしました".to_owned());
                }
                HttpPending::MemoryRunCursor => {
                    self.memory_cursor =
                        MemoryRunCursor::Failed("カーソルの取得がタイムアウトしました".to_owned());
                }
                HttpPending::MemoryRuns => {
                    self.memory_runs_inflight = false;
                    self.memory_runner_error =
                        Some("Memory Runner の実行記録の取得がタイムアウトしました".to_owned());
                }
                HttpPending::MemoryRunChanges { run_id } => {
                    self.memory_run_changes.insert(
                        run_id,
                        MemoryChangesState::Failed(
                            "Memory の変更の取得がタイムアウトしました".to_owned(),
                        ),
                    );
                }
                HttpPending::HubInfo => {
                    self.hub_info = Err("Hub 情報の取得がタイムアウトしました".to_owned());
                }
                HttpPending::Definitions | HttpPending::DefinitionMutation { .. } => {
                    self.definitions.loading = false;
                    self.definitions.error =
                        Some("定義の取得がタイムアウトしました".to_owned());
                }
            }
        }
    }

    fn timeout_pending(&mut self, kind: Pending) {
        match kind {
            Pending::Sessions => {
                self.sessions_inflight = false;
                self.last_error = Some("セッション一覧の取得がタイムアウトしました".to_owned());
            }
            Pending::Nodes => {
                self.nodes_inflight = false;
                self.last_error = Some("ノード一覧の取得がタイムアウトしました".to_owned());
            }
            Pending::Create => {
                if let Some(dialog) = self.new_session.as_mut() {
                    dialog.creating = false;
                    dialog.error =
                        Some("セッション作成がタイムアウトしました。一覧を更新してから再試行してください。".to_owned());
                }
            }
            Pending::Prompt { session_id, .. } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.pending_prompt = None;
                    data.running = true;
                }
                self.last_error = Some(
                    "送信がタイムアウトしました。ターンを停止するか、終わるまで待ってください。"
                        .to_owned(),
                );
            }
            Pending::Steering { session_id, .. } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.pending_steer = None;
                }
                self.last_error = Some("介入の送信がタイムアウトしました".to_owned());
            }
            Pending::Subscribe { session_id } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.subscribing = false;
                    data.error = Some("購読がタイムアウトしました".to_owned());
                }
            }
            Pending::Initialize => {
                self.connection = Connection::Error("initialize がタイムアウトしました".to_owned());
                self.show_settings = true;
                self.connect_error = Some("Hub が initialize に応答しませんでした".to_owned());
            }
            Pending::NodeModels { node_id } => {
                self.node_models.insert(
                    node_id,
                    crate::model::NodeModelsState::Failed(
                        "モデル一覧の取得がタイムアウトしました".to_owned(),
                    ),
                );
            }
            Pending::SetDefaults { .. } => {
                self.settings_error = Some("既定モデルの保存がタイムアウトしました".to_owned());
            }
            Pending::SidecarStatus | Pending::SidecarInstall | Pending::SidecarUpdate => {
                self.sidecar.loading = false;
                self.sidecar.error = Some("サイドカーの操作がタイムアウトしました".to_owned());
            }
            Pending::SidecarOAuthStart
            | Pending::SidecarOAuthStatus
            | Pending::SidecarOAuthCallback
            | Pending::SidecarOAuthCancel => {
                self.sidecar.oauth_busy = false;
                self.sidecar.error = Some("ログイン操作がタイムアウトしました".to_owned());
            }
            Pending::SetConfigOption { .. } => {
                self.composer_error = Some("設定の変更がタイムアウトしました".to_owned());
            }
            Pending::SetTitle { .. } => {
                self.composer_error = Some("セッション名の変更がタイムアウトしました".to_owned());
            }
            Pending::Cancel { .. } => {
                self.composer_error = Some("キャンセルがタイムアウトしました".to_owned());
            }
            Pending::PermissionRespond { .. } => {
                self.composer_error = Some("承認応答がタイムアウトしました".to_owned());
            }
        }
    }

    fn handle_http(
        &mut self,
        id: u64,
        status: u16,
        body: Result<Vec<u8>, String>,
        tx: &mut Tx,
    ) -> bool {
        let Some(entry) = self.pending_http.remove(&id) else {
            return false;
        };
        let pending = entry.kind;
        if status == 401 || status == 403 {
            self.connection = Connection::Error("認証に失敗しました".to_owned());
            self.show_settings = true;
            self.connect_error = Some("Hub がこのトークンを拒否しました（401/403）。".to_owned());
            return true;
        }
        match pending {
            HttpPending::Projects => {
                self.projects_inflight = false;
                match body.and_then(|body| {
                    serde_json::from_slice::<Value>(&body)
                        .map_err(|error| format!("projects: {error}"))
                }) {
                    Ok(value) => {
                        if let Some(projects) = value.get("projects").and_then(Value::as_array) {
                            self.projects = projects
                                .iter()
                                .filter_map(|project| serde_json::from_value(project.clone()).ok())
                                .collect();
                        }
                    }
                    Err(error) => self.last_error = Some(error),
                }
                true
            }
            HttpPending::MemoryRunCursor => {
                self.memory_cursor = crate::model::parse_memory_cursor(status, body);
                true
            }
            HttpPending::Memory => {
                self.memory_inflight = false;
                self.memory_error = None;
                match body.and_then(|body| {
                    serde_json::from_slice::<Value>(&body)
                        .map_err(|error| format!("memory: {error}"))
                }) {
                    Ok(value) => {
                        self.memory = value
                            .get("scopes")
                            .and_then(Value::as_array)
                            .map(|scopes| {
                                scopes
                                    .iter()
                                    .filter_map(|scope| serde_json::from_value(scope.clone()).ok())
                                    .collect()
                            })
                            .unwrap_or_default();
                    }
                    Err(error) => self.memory_error = Some(error),
                }
                true
            }
            HttpPending::MemoryRuns => {
                match body.and_then(|body| crate::model::parse_memory_runs(&body)) {
                    Ok(runs) => {
                        self.memory_runs_inflight = false;
                        self.memory_runner_error = None;
                        self.memory_runs = runs;
                        if let Some(OpsSelection::MemoryRun(run_id)) = self.ops_selected.clone()
                            && !self.memory_run_changes.contains_key(&run_id)
                        {
                            self.request_memory_run_changes(&run_id);
                        }
                    }
                    Err(error) => {
                        self.memory_runs_inflight = false;
                        self.memory_runner_error = Some(error);
                    }
                }
                true
            }
            HttpPending::MemoryRunChanges { run_id } => {
                let state = match (status, body) {
                    (200, Ok(bytes)) => match crate::model::parse_memory_changes(&bytes) {
                        Ok(changes) => MemoryChangesState::Loaded(changes),
                        Err(error) => MemoryChangesState::Failed(error),
                    },
                    (200, Err(error)) => MemoryChangesState::Failed(error),
                    (status, _) => MemoryChangesState::Failed(format!("HTTP {status}")),
                };
                self.memory_run_changes.insert(run_id, state);
                true
            }
            HttpPending::HubInfo => {
                self.hub_info = body.and_then(|body| {
                    serde_json::from_slice::<crate::model::HubInfo>(&body)
                        .map_err(|error| format!("hub: {error}"))
                });
                true
            }
            HttpPending::Definitions => {
                self.definitions.loading = false;
                match (status, body) {
                    (200, Ok(bytes)) => match crate::definitions::parse_manifest(&bytes) {
                        Ok((skills, mcp_servers)) => {
                            self.definitions.skills = skills;
                            self.definitions.mcp_servers = mcp_servers;
                            self.definitions.loaded = true;
                            self.definitions.error = None;
                        }
                        Err(error) => self.definitions.error = Some(error),
                    },
                    (_, Ok(bytes)) => {
                        self.definitions.error = Some(format!(
                            "定義を取得できませんでした（HTTP {status}）: {}",
                            String::from_utf8_lossy(&bytes).chars().take(200).collect::<String>()
                        ));
                    }
                    (_, Err(error)) => self.definitions.error = Some(error),
                }
                true
            }
            HttpPending::DefinitionMutation { notice } => {
                match (status, body) {
                    (200..=299, _) => {
                        self.definitions.notice = Some(notice);
                        self.definition_json_input = TextEdit::new("");
                        self.request_definitions();
                    }
                    (_, Ok(bytes)) => {
                        self.definitions.error = Some(format!(
                            "保存できませんでした（HTTP {status}）: {}",
                            String::from_utf8_lossy(&bytes).chars().take(200).collect::<String>()
                        ));
                    }
                    (_, Err(error)) => self.definitions.error = Some(error),
                }
                true
            }
            HttpPending::HistoryPage {
                session_id,
                load_token,
            } => {
                let Some(data) = self.data.get_mut(&session_id) else {
                    return false;
                };
                if data.load_token != load_token {
                    return false;
                }
                if status != 200 {
                    data.loading = false;
                    data.error = Some(format!("履歴の取得に失敗しました（HTTP {status}）"));
                    return true;
                }
                let body = match body {
                    Ok(body) => body,
                    Err(error) => {
                        data.loading = false;
                        data.error = Some(error);
                        return true;
                    }
                };
                let value: Value = match serde_json::from_slice(&body) {
                    Ok(value) => value,
                    Err(error) => {
                        data.loading = false;
                        data.error = Some(format!("履歴が JSON ではありません: {error}"));
                        return true;
                    }
                };
                let events: Vec<CanonicalEvent> = value
                    .get("events")
                    .and_then(Value::as_array)
                    .map(|items| {
                        items
                            .iter()
                            .filter_map(|item| serde_json::from_value(item.clone()).ok())
                            .collect()
                    })
                    .unwrap_or_default();
                let count = events.len();
                for event in events {
                    data.apply_event(&event);
                }
                // History is already whole: it lands as it is, without the
                // glide that shows a reply growing as it streams.
                tx.instant();
                if count >= PAGE_SIZE {
                    let after = data.last_event_id.clone();
                    let Some(endpoints) = self.endpoints.clone() else {
                        data.loading = false;
                        data.error = Some("Hub URL が設定から消えました".to_owned());
                        return true;
                    };
                    self.request_history_page(&session_id, load_token, after, &endpoints);
                } else {
                    data.loaded = true;
                    data.loading = false;
                    let cursor = data.last_event_id.clone();
                    self.ensure_subscribed(&session_id, cursor);
                    if self.selected.as_deref() == Some(session_id.as_str()) {
                        self.sync_title(tx);
                    }
                }
                true
            }
        }
    }

    fn clear_command_draft(&mut self) {
        self.draft = TextEdit::new("");
        self.draft.focused = true;
        self.slash_index = 0;
        self.slash_dismissed = None;
    }

    /// The Pi slash commands the client answers itself. A name outside that
    /// list is left to the node's prompt, which expands extension commands,
    /// prompt templates, and skills.
    fn run_builtin_command(&mut self, text: &str, tx: &mut Tx) -> bool {
        let Some(rest) = text.trim().strip_prefix('/') else {
            return false;
        };
        let mut parts = rest.splitn(2, char::is_whitespace);
        let name = parts.next().unwrap_or_default();
        if !crate::model::builtin_slash_commands()
            .iter()
            .any(|command| command.name == name)
        {
            return false;
        }
        let args = parts.next().unwrap_or_default().trim().to_owned();
        self.composer_notice = None;
        let composing = self.screen == Screen::Composer;
        let selected = self.selected.clone();
        if composing && !matches!(name, "model" | "new" | "settings") {
            self.composer_error = Some("このコマンドはセッション開始後に使えます".to_owned());
            self.clear_command_draft();
            return true;
        }
        match name {
            "model" => {
                if composing {
                    if args.is_empty() {
                        self.toggle_composer_model_menu();
                    } else {
                        let resolved = self
                            .new_session
                            .as_ref()
                            .and_then(|composer| composer.node_id.as_deref())
                            .and_then(|node_id| self.node_models_of(node_id))
                            .and_then(|state| state.loaded())
                            .and_then(|listing| {
                                listing
                                    .models
                                    .iter()
                                    .find(|model| {
                                        model.id.eq_ignore_ascii_case(&args)
                                            || model.name.eq_ignore_ascii_case(&args)
                                    })
                                    .map(|model| format!("{}/{}", model.provider, model.id))
                            });
                        match resolved {
                            Some(value) => self.set_composer_model(Some(value)),
                            None => {
                                self.composer_error =
                                    Some(format!("モデル『{args}』がノードの一覧にありません"));
                            }
                        }
                    }
                    self.clear_command_draft();
                    return true;
                }
                let Some(session_id) = selected else {
                    self.composer_error = Some("先にセッションを選んでください".to_owned());
                    return true;
                };
                if self.data.get(&session_id).is_some_and(|data| data.closed) {
                    self.composer_error =
                        Some("このセッションは終了済みです（読み取り専用）".to_owned());
                    return true;
                }
                if self
                    .data
                    .get(&session_id)
                    .is_some_and(|data| data.is_running())
                {
                    self.composer_error = Some("実行中はモデルを変えられません".to_owned());
                    return true;
                }
                if args.is_empty() {
                    self.model_picker_open = Some(session_id.clone());
                    if let Some(node_id) = self.model_picker_node() {
                        self.request_node_models(node_id);
                    }
                } else {
                    let resolved = self
                        .data
                        .get(&session_id)
                        .and_then(|data| self.node_models_of(&data.summary.node_id))
                        .and_then(|state| state.loaded())
                        .and_then(|listing| {
                            if args.contains('/') {
                                Some(args.clone())
                            } else {
                                listing
                                    .models
                                    .iter()
                                    .find(|model| {
                                        model.id.eq_ignore_ascii_case(&args)
                                            || model.name.eq_ignore_ascii_case(&args)
                                    })
                                    .map(|model| format!("{}/{}", model.provider, model.id))
                            }
                        });
                    match resolved {
                        Some(value) => self.set_session_config(&session_id, "model", value),
                        None => {
                            self.composer_error =
                                Some(format!("モデル『{args}』がノードの一覧にありません"));
                        }
                    }
                }
            }
            "thinking" => {
                let Some(session_id) = selected else {
                    self.composer_error = Some("先にセッションを選んでください".to_owned());
                    return true;
                };
                if self
                    .data
                    .get(&session_id)
                    .is_some_and(|data| data.is_running())
                {
                    self.composer_error = Some("実行中は思考レベルを変えられません".to_owned());
                    return true;
                }
                if args.is_empty() {
                    let current = self
                        .data
                        .get(&session_id)
                        .and_then(|data| data.model.clone())
                        .unwrap_or_else(|| "モデル不明".to_owned());
                    let levels =
                        self.data
                            .get(&session_id)
                            .and_then(|data| self.node_models_of(&data.summary.node_id))
                            .and_then(|state| state.loaded())
                            .and_then(|listing| {
                                listing.models.iter().find(|model| {
                                    format!("{}/{}", model.provider, model.id) == current
                                })
                            })
                            .map(|model| model.thinking_levels.join(" / "))
                            .unwrap_or_else(|| "現在のモデルでは設定できません".to_owned());
                    self.composer_error = None;
                    self.composer_notice =
                        Some(format!("思考レベル: {levels}（/thinking <level>）"));
                } else {
                    self.set_session_config(&session_id, "thought_level", args);
                }
            }
            "name" => {
                let Some(session_id) = selected else {
                    self.composer_error = Some("先にセッションを選んでください".to_owned());
                    return true;
                };
                if args.is_empty() {
                    let title = self
                        .data
                        .get(&session_id)
                        .map(|data| data.display_title())
                        .unwrap_or_default();
                    self.composer_error = None;
                    self.composer_notice = Some(format!("セッション名: {title}"));
                } else {
                    let id = self.send_request(
                        protocol::SESSIONS_SET_TITLE,
                        json!({ "session_id": session_id, "title": args }),
                        Pending::SetTitle {
                            session_id: session_id.clone(),
                            title: args,
                        },
                        Some(Duration::from_secs(20)),
                    );
                    if id.is_none() {
                        self.composer_error = Some("Hub に接続していません".to_owned());
                    }
                }
            }
            "session" => {
                let Some(session_id) = selected else {
                    self.composer_error = Some("先にセッションを選んでください".to_owned());
                    return true;
                };
                if let Some(data) = self.data.get(&session_id) {
                    let cwd = data.cwd.clone().unwrap_or_else(|| "（未設定）".to_owned());
                    self.composer_error = None;
                    self.composer_notice = Some(format!(
                        "{} · {} · {} turns · {} tokens · ${:.4}",
                        data.display_title(),
                        cwd,
                        data.usage.turns,
                        data.usage.total_tokens,
                        data.usage.cost_usd,
                    ));
                }
            }
            "copy" => {
                let Some(session_id) = selected else {
                    self.composer_error = Some("先にセッションを選んでください".to_owned());
                    return true;
                };
                let last = self.data.get(&session_id).and_then(|data| {
                    data.items.iter().rev().find_map(|item| match &item.kind {
                        crate::model::ItemKind::AssistantText { text, .. }
                            if !text.trim().is_empty() =>
                        {
                            Some(text.clone())
                        }
                        _ => None,
                    })
                });
                match last {
                    Some(text) => {
                        tx.copy(text);
                        self.composer_error = None;
                        self.composer_notice = Some("最後の応答をコピーしました".to_owned());
                    }
                    None => {
                        self.composer_error = Some("コピーする応答がありません".to_owned());
                    }
                }
            }
            "new" => {
                self.attachments.clear();
                self.open_new_session(None);
            }
            "settings" => {
                self.show_settings = true;
            }
            _ => return false,
        }
        self.clear_command_draft();
        true
    }

    pub fn send_current(&mut self, tx: &mut Tx) {
        let text = self.draft.text.trim().to_owned();
        if text.is_empty() && self.attachments.is_empty() {
            return;
        }
        if text.starts_with('/') && self.run_builtin_command(&text, tx) {
            return;
        }
        self.composer_notice = None;
        let Some(session_id) = self.selected.clone() else {
            self.composer_error = Some("先にセッションを選んでください".to_owned());
            return;
        };
        let Some(data) = self.data.get(&session_id) else {
            return;
        };
        if data.closed {
            self.composer_error = Some("このセッションは終了済みです（読み取り専用）".to_owned());
            return;
        }
        if !self.ws_ready() {
            self.composer_error = Some("Hub に接続していません".to_owned());
            return;
        }
        let running = data.is_running();
        if running {
            // Steering carries text only on this protocol; a file cannot ride
            // with it, and silently dropping the attachment would lose work.
            if !self.attachments.is_empty() {
                self.composer_error = Some("実行中の介入にはファイルを添付できません".to_owned());
                return;
            }
            self.send_steer_text(&session_id, text, tx);
        } else {
            let attachments = std::mem::take(&mut self.attachments);
            self.send_prompt_attachments(&session_id, text, attachments, tx);
        }
    }

    fn send_prompt_attachments(
        &mut self,
        session_id: &str,
        text: String,
        attachments: Vec<ComposerAttachment>,
        tx: &mut Tx,
    ) {
        let (body, blocks) = compose_prompt(&text, &attachments);
        let data = self.ensure_data(session_id);
        data.summary.status = "active".to_owned();
        data.push_pending_user(body.clone(), false);
        data.running = true;
        self.draft = TextEdit::new("");
        self.draft.focused = true;
        self.composer_error = None;
        let params = json!({
            "session_id": session_id,
            "blocks": blocks
        });
        let id = self.send_request(
            protocol::SESSIONS_PROMPT,
            params,
            Pending::Prompt {
                session_id: session_id.to_owned(),
                text: body.clone(),
            },
            None,
        );
        if id.is_none() {
            if let Some(data) = self.data.get_mut(session_id) {
                data.remove_pending_user(&body, false);
                data.running = false;
            }
            self.restore_draft(&text);
            if !attachments.is_empty() {
                self.attachments = attachments;
            }
        } else if let Some(data) = self.data.get_mut(session_id) {
            data.pending_prompt = id;
            self.sync_title(tx);
        }
    }

    fn send_steer_text(&mut self, session_id: &str, text: String, tx: &mut Tx) {
        let data = self.ensure_data(session_id);
        data.summary.status = "active".to_owned();
        data.push_pending_user(text.clone(), true);
        self.draft = TextEdit::new("");
        self.draft.focused = true;
        self.composer_error = None;
        let params = json!({
            "session_id": session_id,
            "text": text,
        });
        let id = self.send_request(
            protocol::SESSIONS_STEER,
            params,
            Pending::Steering {
                session_id: session_id.to_owned(),
                text: text.clone(),
            },
            Some(Duration::from_secs(20)),
        );
        if id.is_none() {
            if let Some(data) = self.data.get_mut(session_id) {
                data.remove_pending_user(&text, true);
            }
            self.restore_draft(&text);
        } else if let Some(data) = self.data.get_mut(session_id) {
            data.pending_steer = id;
        }
        let _ = tx;
    }

    fn restore_draft(&mut self, text: &str) {
        if self.draft.text.trim().is_empty() {
            self.draft = TextEdit::new(text);
            self.draft.focused = true;
        }
    }

    /// Whether the screen in front of the user has a composer that can carry
    /// files: the new-session screen, or a live session's chat.
    pub fn can_attach_files(&self) -> bool {
        match self.screen {
            Screen::Composer => self.new_session.is_some(),
            Screen::Session => {
                self.session_tab == SessionTab::Chat
                    && self.selected_data().is_some_and(|data| !data.closed)
            }
            Screen::Ops => false,
        }
    }

    /// Reads each path now: an unreadable file or an oversized one is said at
    /// the moment it is picked, not after the user believes it was attached.
    pub fn attach_files(&mut self, paths: &[PathBuf]) {
        if !self.can_attach_files() {
            self.composer_error = Some("この画面ではファイルを添付できません".to_owned());
            return;
        }
        let mut errors = Vec::new();
        for path in paths {
            let key = path.display().to_string();
            if self
                .attachments
                .iter()
                .any(|attachment| attachment.path == key)
            {
                continue;
            }
            match read_attachment(path) {
                Ok(attachment) => self.attachments.push(attachment),
                Err(error) => errors.push(error),
            }
        }
        if !errors.is_empty() {
            self.composer_error = Some(errors.join("\n"));
        } else if !self.attachments.is_empty() {
            self.composer_error = None;
        }
        self.draft.focused = true;
    }

    /// Takes what a paste found that a text field cannot hold: files taken
    /// from a file manager, and a screenshot or copied image. Plain text
    /// returns false so the editor inserts it as usual.
    pub fn paste_clipboard(&mut self, content: &ClipboardContent) -> bool {
        let files = content.files();
        if files.is_empty() && content.image().is_none() {
            return false;
        }
        if !self.can_attach_files() {
            self.composer_error = Some("この画面ではファイルを添付できません".to_owned());
            return true;
        }
        if files.is_empty() {
            // A file list already names a raster image by its path; the image
            // form beside it is the same picture.
            if let Some(image) = content.image() {
                self.attach_image(image);
            }
        } else {
            self.attach_files(files);
        }
        true
    }

    fn attach_image(&mut self, image: &ClipboardImage) {
        let png = image.png();
        if png.len() as u64 > MAX_ATTACHMENT_BYTES {
            self.composer_error = Some(format!(
                "貼り付け画像: 大きすぎます（{} MB まで）",
                MAX_ATTACHMENT_BYTES / (1024 * 1024)
            ));
            return;
        }
        self.pasted_images += 1;
        self.attachments
            .push(clipboard_image_attachment(image, self.pasted_images));
        self.composer_error = None;
        self.draft.focused = true;
    }

    pub fn pick_attachments(&mut self, tx: &mut Tx) {
        if !self.can_attach_files() {
            self.composer_error = Some("この画面ではファイルを添付できません".to_owned());
            return;
        }
        tx.open_files(
            FileDialogOptions {
                title: "添付するファイルを選択".to_owned(),
                ..FileDialogOptions::default()
            },
            |s: &mut AppState, result, _tx| match result {
                Ok(Some(paths)) => s.attach_files(&paths),
                Ok(None) => {}
                Err(error) => {
                    s.composer_error = Some(format!("ファイル選択を開けませんでした: {}", error.0));
                }
            },
        );
    }

    pub fn remove_attachment(&mut self, index: usize) {
        if index < self.attachments.len() {
            self.attachments.remove(index);
            self.draft.focused = true;
        }
    }

    /// The command-name prefix being typed on the first line, or `None` while
    /// the draft is not in a slash command name. Pi only offers its command
    /// menu on the first line and before the first space.
    pub fn slash_prefix(&self) -> Option<String> {
        if self.screen == Screen::Ops {
            return None;
        }
        if self.slash_dismissed.as_deref() == Some(self.draft.text.as_str()) {
            return None;
        }
        let first = self.draft.text.lines().next().unwrap_or_default();
        let rest = first.trim_start().strip_prefix('/')?;
        if rest.chars().any(char::is_whitespace) {
            return None;
        }
        Some(rest.to_lowercase())
    }

    pub fn slash_candidates(&self) -> Vec<crate::model::SlashCommand> {
        let Some(prefix) = self.slash_prefix() else {
            return Vec::new();
        };
        let mut candidates = Vec::new();
        let mut seen = std::collections::HashSet::new();
        for command in crate::model::builtin_slash_commands() {
            if !seen.insert(command.name.clone()) {
                continue;
            }
            if command.name.to_lowercase().starts_with(&prefix) {
                candidates.push(command);
            }
        }
        if self.screen == Screen::Session
            && let Some(data) = self.selected_data()
        {
            for command in &data.commands {
                if !seen.insert(command.name.clone()) {
                    continue;
                }
                if command.name.to_lowercase().starts_with(&prefix) {
                    candidates.push(command.clone());
                }
            }
        }
        candidates
    }

    /// The row the arrow keys and Enter act on, clamped to the filtered list.
    pub fn slash_selected(&self) -> usize {
        let count = self.slash_candidates().len();
        if count == 0 {
            0
        } else {
            self.slash_index % count
        }
    }

    pub fn move_slash_selection(&mut self, delta: isize) {
        let count = self.slash_candidates().len();
        if count == 0 {
            return;
        }
        let current = self.slash_index % count;
        self.slash_index = (current as isize + delta).rem_euclid(count as isize) as usize;
    }

    pub fn choose_slash_command(&mut self, name: &str) {
        self.draft = TextEdit::new(format!("/{name} "));
        self.draft.focused = true;
        self.draft.set_caret(self.draft.text.len());
        self.slash_index = 0;
        self.slash_dismissed = None;
    }

    pub fn dismiss_slash_menu(&mut self) {
        self.slash_dismissed = Some(self.draft.text.clone());
    }

    pub fn accept_slash_selection(&mut self) {
        let name = self
            .slash_candidates()
            .get(self.slash_selected())
            .map(|command| command.name.clone());
        if let Some(name) = name {
            self.choose_slash_command(&name);
        }
    }

    /// Keys the slash menu owns while it is open. A consumed key never reaches
    /// the text field, so Up/Down move the menu rather than the caret.
    pub fn slash_key(state: &mut AppState, event: &rune::KeyEvent, tx: &mut Tx) -> bool {
        if state.slash_prefix().is_none() {
            return false;
        }
        // The menu scrolls past eight rows; the row the keys move to stays
        // in view.
        let mut reveal = |state: &mut AppState, delta: isize| {
            state.move_slash_selection(delta);
            if let Some(command) = state.slash_candidates().get(state.slash_selected()) {
                tx.scroll_into_view_in("slash-menu", format!("slash-command:{}", command.name));
            }
        };
        match event.key {
            rune::Key::Escape => {
                state.dismiss_slash_menu();
                true
            }
            rune::Key::Up => {
                reveal(state, -1);
                true
            }
            rune::Key::Down => {
                reveal(state, 1);
                true
            }
            rune::Key::Tab => {
                state.accept_slash_selection();
                true
            }
            rune::Key::Enter if !event.mods.shift => {
                state.accept_slash_selection();
                true
            }
            _ => false,
        }
    }

    pub fn cancel_turn(&mut self) {
        let Some(session_id) = self.selected.clone() else {
            return;
        };
        if !self.ws_ready() {
            return;
        }
        let id = self.send_request(
            protocol::SESSIONS_CANCEL,
            json!({ "session_id": session_id }),
            Pending::Cancel {
                session_id: session_id.clone(),
            },
            Some(Duration::from_secs(15)),
        );
        if id.is_none() {
            self.composer_error = Some("キャンセルを送れませんでした".to_owned());
        }
    }

    pub fn respond_permission(&mut self, session_id: String, request_id: String, decision: String) {
        self.send_request(
            protocol::PERMISSIONS_RESPOND,
            json!({
                "session_id": session_id,
                "request_id": request_id,
                "decision": decision,
            }),
            Pending::PermissionRespond {
                session_id,
                request_id,
            },
            Some(Duration::from_secs(20)),
        );
    }

    pub fn retry_selected(&mut self, tx: &mut Tx) {
        let Some(session_id) = self.selected.clone() else {
            return;
        };
        if let Some(data) = self.data.get_mut(&session_id) {
            data.loaded = false;
            data.loading = false;
            data.error = None;
        }
        self.ensure_loaded(&session_id);
        tx.request_poll();
    }

    /// Opens the composer screen. `project` preselects a project row (`+` on a
    /// sidebar project); plain `＋ 新規` passes none and starts unattached.
    pub fn open_new_session(&mut self, project: Option<String>) {
        let node_id = self.pick_online_node_for(project.as_deref());
        let target = match project {
            Some(project_id) => ComposerTarget::Project(project_id),
            None => ComposerTarget::None,
        };
        let mut composer = NewSessionComposer::unattached(node_id);
        composer.target = target;
        self.new_session = Some(composer);
        self.reconcile_composer_node();
        self.screen = Screen::Composer;
        self.draft.focused = true;
    }

    fn pick_online_node_for(&self, project_id: Option<&str>) -> Option<String> {
        if let Some(project_id) = project_id
            && let Some(node) = self.nodes.iter().find(|node| {
                node.online
                    && node
                        .projects
                        .iter()
                        .any(|p| p.project_id == project_id && p.local_path.is_some())
            })
        {
            return Some(node.node_id.clone());
        }
        self.nodes
            .iter()
            .find(|node| node.online && node.projects.iter().any(|p| p.local_path.is_some()))
            .or_else(|| self.nodes.iter().find(|node| node.online))
            .map(|node| node.node_id.clone())
    }

    fn node_has_project(&self, node_id: &str, project_id: &str) -> bool {
        self.node(node_id).is_some_and(|node| {
            node.projects
                .iter()
                .any(|p| p.project_id == project_id && p.local_path.is_some())
        })
    }

    fn reconcile_composer_node(&mut self) {
        let Some(composer) = self.new_session.as_ref() else {
            return;
        };
        let current_online = composer
            .node_id
            .as_deref()
            .and_then(|id| self.node(id))
            .is_some_and(|node| node.online);
        let wanted_project = match &composer.target {
            ComposerTarget::Project(project_id) => Some(project_id.clone()),
            _ => None,
        };
        let next_node = if current_online {
            composer.node_id.clone()
        } else {
            self.pick_online_node_for(wanted_project.as_deref())
        };
        let project_valid = match (&next_node, &wanted_project) {
            (Some(node_id), Some(project_id)) => self.node_has_project(node_id, project_id),
            (_, None) => true,
            (None, Some(_)) => true,
        };
        if let Some(composer) = self.new_session.as_mut() {
            composer.node_id = next_node;
            if !project_valid {
                composer.target = ComposerTarget::None;
            }
        }
    }

    pub fn set_composer_node(&mut self, node_id: String) {
        let project_id = self
            .new_session
            .as_ref()
            .and_then(|composer| match &composer.target {
                ComposerTarget::Project(project_id) => Some(project_id.clone()),
                _ => None,
            });
        let keep_project = project_id
            .as_deref()
            .is_none_or(|pid| self.node_has_project(&node_id, pid));
        if let Some(composer) = self.new_session.as_mut() {
            composer.node_id = Some(node_id);
            composer.node_menu_open = false;
            composer.project_menu_open = false;
            composer.error = None;
            if !keep_project {
                composer.target = ComposerTarget::None;
            }
            // The new node's listing owns the choices now; a model it cannot
            // run would fail at creation, so the selection falls back to the
            // node's default.
            composer.model = None;
            composer.model_menu_open = false;
        }
    }

    pub fn set_composer_target(&mut self, target: ComposerTarget) {
        let focus_path = matches!(target, ComposerTarget::Path);
        if let Some(composer) = self.new_session.as_mut() {
            composer.target = target;
            composer.project_menu_open = false;
            composer.node_menu_open = false;
            composer.model_menu_open = false;
            composer.error = None;
            if focus_path {
                composer.path_input.focused = true;
            }
        }
    }

    pub fn toggle_composer_project_menu(&mut self) {
        if let Some(composer) = self.new_session.as_mut() {
            composer.project_menu_open = !composer.project_menu_open;
            composer.node_menu_open = false;
            composer.model_menu_open = false;
        }
    }

    pub fn toggle_composer_node_menu(&mut self) {
        if let Some(composer) = self.new_session.as_mut() {
            composer.node_menu_open = !composer.node_menu_open;
            composer.project_menu_open = false;
            composer.model_menu_open = false;
        }
    }

    pub fn toggle_composer_model_menu(&mut self) {
        if let Some(composer) = self.new_session.as_mut() {
            composer.model_menu_open = !composer.model_menu_open;
            composer.project_menu_open = false;
            composer.node_menu_open = false;
            if composer.model_menu_open
                && let Some(node_id) = composer.node_id.clone()
            {
                // Re-reading on every open keeps a credential added from a
                // terminal visible without a restart, as the chat picker does.
                self.request_node_models(node_id);
            }
        }
    }

    /// Chooses the first turn's model. The list a menu shows is the chosen
    /// node's own, so a node switch drops a choice that node cannot run.
    pub fn set_composer_model(&mut self, model: Option<String>) {
        if let Some(composer) = self.new_session.as_mut() {
            composer.model = model;
            composer.model_menu_open = false;
            composer.error = None;
        }
    }

    pub fn close_composer_menus(&mut self) {
        if let Some(composer) = self.new_session.as_mut() {
            composer.project_menu_open = false;
            composer.node_menu_open = false;
            composer.model_menu_open = false;
        }
    }

    /// True when the composer's selected node runs on the same OS as this GUI,
    /// so the local OS folder picker produces paths that node can open.
    pub fn composer_can_pick_local_folder(&self) -> bool {
        let host_os = if cfg!(target_os = "windows") {
            "windows"
        } else if cfg!(target_os = "macos") {
            "macos"
        } else {
            "linux"
        };
        let Some(node_id) = self
            .new_session
            .as_ref()
            .and_then(|composer| composer.node_id.as_deref())
        else {
            return true;
        };
        self.node(node_id)
            .is_none_or(|node| node.host_os == host_os)
    }

    pub fn choose_composer_path(&mut self, tx: &mut Tx) {
        self.close_composer_menus();
        if self.composer_can_pick_local_folder() {
            self.pick_composer_folder(tx);
        } else {
            self.set_composer_target(ComposerTarget::Path);
        }
    }

    pub fn pick_composer_folder(&mut self, tx: &mut Tx) {
        let initial_dir = self.new_session.as_ref().and_then(|composer| {
            let trimmed = composer.path_input.text.trim();
            if trimmed.is_empty() {
                None
            } else {
                let path = std::path::PathBuf::from(trimmed);
                path.is_dir().then_some(path)
            }
        });
        tx.open_folder(
            FileDialogOptions {
                title: "作業フォルダを選択".to_owned(),
                directory: initial_dir,
                ..FileDialogOptions::default()
            },
            |s: &mut AppState, result, _tx| match result {
                Ok(Some(path)) => {
                    if let Some(composer) = s.new_session.as_mut() {
                        composer.target = ComposerTarget::Path;
                        composer.path_input = TextEdit::new(path.display().to_string());
                        composer.project_menu_open = false;
                        composer.node_menu_open = false;
                        composer.model_menu_open = false;
                        composer.error = None;
                    }
                    s.draft.focused = true;
                }
                Ok(None) => {}
                Err(error) => {
                    if let Some(composer) = s.new_session.as_mut() {
                        composer.error =
                            Some(format!("フォルダ選択を開けませんでした: {}", error.0));
                    }
                }
            },
        );
    }

    /// Sends the composer's draft as the first message of a new session. The
    /// session is created and the text goes on it; a failure returns the text
    /// to the composer.
    pub fn create_session(&mut self) {
        let Some(dialog) = self.new_session.as_mut() else {
            return;
        };
        let Some(node_id) = dialog.node_id.clone() else {
            dialog.error = Some("オンラインのノードを選んでください".to_owned());
            return;
        };
        let text = self.draft.text.trim().to_owned();
        if text.is_empty() && self.attachments.is_empty() {
            dialog.error = Some("最初のメッセージを入力してください".to_owned());
            return;
        }
        let mut params = json!({
            "node_id": node_id,
        });
        match dialog.target.clone() {
            ComposerTarget::Project(project_id) => {
                params["project_id"] = Value::String(project_id);
            }
            ComposerTarget::Path => {
                let path = dialog.path_input.text.trim().to_owned();
                if path.is_empty() {
                    dialog.error = Some("ノード上の絶対パスを入力してください".to_owned());
                    return;
                }
                params["local_path"] = Value::String(path);
            }
            ComposerTarget::None => {
                // The node mints a scratch workspace.
            }
        }
        // Applied at creation, so the first turn runs on it and the canonical
        // log records one model selection instead of two.
        if let Some(model) = dialog.model.clone() {
            params["model"] = Value::String(model);
        }
        dialog.creating = true;
        dialog.error = None;
        let id = self.send_request(
            protocol::SESSIONS_CREATE,
            params,
            Pending::Create,
            Some(Duration::from_secs(60)),
        );
        if id.is_none()
            && let Some(dialog) = self.new_session.as_mut()
        {
            dialog.creating = false;
            dialog.error = Some("Hub に接続していません".to_owned());
        }
    }

    /// Sends the composer's draft as the first message of a new session. The
    /// session is created and the text goes on it; a failure returns the text
    /// to the composer.
    pub fn send_composer(&mut self, tx: &mut Tx) {
        let text = self.draft.text.trim().to_owned();
        if text.starts_with('/') && self.run_builtin_command(&text, tx) {
            return;
        }
        self.composer_notice = None;
        self.create_session();
        let _ = tx;
    }

    /// The path the composer screen's "パスを指定" field edits.
    pub fn composer_path(&self) -> &TextEdit {
        static EMPTY: std::sync::OnceLock<TextEdit> = std::sync::OnceLock::new();
        self.new_session
            .as_ref()
            .map(|composer| &composer.path_input)
            .unwrap_or_else(|| EMPTY.get_or_init(|| TextEdit::new("")))
    }

    pub fn composer_path_mut(&mut self) -> &mut TextEdit {
        self.new_session
            .as_mut()
            .map(|composer| &mut composer.path_input)
            .expect("composer path input exists only on the composer screen")
    }

    /// A created session takes the composer's text as its first turn.
    pub fn finish_create_session(&mut self, session_id: String, tx: &mut Tx) {
        self.new_session = None;
        self.screen = Screen::Session;
        self.sessions_inflight = false;
        self.next_sessions_poll = self.now;
        self.select_session(session_id.clone(), tx);
        let text = self.draft.text.trim().to_owned();
        let attachments = std::mem::take(&mut self.attachments);
        if !text.is_empty() || !attachments.is_empty() {
            self.draft = TextEdit::new("");
            self.send_prompt_attachments(&session_id, text, attachments, tx);
        }
    }

    pub fn open_ops(&mut self, tab: OpsTab, tx: &mut Tx) {
        self.screen = Screen::Ops;
        self.ops_tab = tab;
        self.next_ops_poll = 0.0;
        self.request_ops();
        tx.request_poll();
    }

    /// Memory sources and Memory Runner records point at a statement: open its
    /// session's trajectory with that event picked. The history may still be
    /// loading, so the event is held until a row carries it.
    pub fn open_event_in_trajectory(&mut self, session_id: String, event_id: String, tx: &mut Tx) {
        self.select_session(session_id, tx);
        self.traj_target = Some(event_id);
        self.set_session_tab(SessionTab::Trajectory, tx);
        self.settle_traj_target();
    }

    /// Picks the trajectory row of the event a link asked for, once the
    /// session's history holds it.
    fn settle_traj_target(&mut self) -> bool {
        let Some(event_id) = self.traj_target.clone() else {
            return false;
        };
        let Some(row) = self.selected_data().and_then(|data| {
            data.items
                .iter()
                .find(|item| item.event_id.as_deref() == Some(event_id.as_str()))
                .map(|item| item.id.clone())
        }) else {
            return false;
        };
        self.traj_selected = Some(row);
        self.traj_target = None;
        true
    }

    pub fn set_session_tab(&mut self, tab: SessionTab, tx: &mut Tx) {
        self.session_tab = tab;
        if tab == SessionTab::Trajectory && self.traj_selected.is_none() {
            self.traj_selected = self
                .selected_data()
                .and_then(|data| data.items.last().map(|item| item.id.clone()));
        }
        tx.request_poll();
    }

    pub fn set_ops_tab(&mut self, tab: OpsTab, tx: &mut Tx) {
        self.ops_tab = tab;
        tx.request_poll();
    }

    pub fn toggle_ops_show_retired_memory(&mut self) {
        self.ops_show_retired_memory = !self.ops_show_retired_memory;
    }

    pub fn select_ops_node(&mut self, node_id: String, tx: &mut Tx) {
        self.ops_node = Some(node_id.clone());
        self.ops_selected = Some(OpsSelection::Node(node_id));
        tx.request_poll();
    }

    /// A session's node, as the ops screen shows it.
    pub fn open_node_in_ops(&mut self, node_id: String, tx: &mut Tx) {
        self.open_ops(OpsTab::Nodes, tx);
        self.select_ops_node(node_id, tx);
    }

    pub fn select_memory_unit(&mut self, scope: String, id: String, tx: &mut Tx) {
        self.ops_selected = Some(OpsSelection::MemoryUnit { scope, id });
        tx.request_poll();
    }

    pub fn select_ops_run(&mut self, run_id: String, tx: &mut Tx) {
        self.ops_selected = Some(OpsSelection::MemoryRun(run_id.clone()));
        if !matches!(
            self.memory_run_changes.get(&run_id),
            Some(MemoryChangesState::Loaded(_) | MemoryChangesState::Loading)
        ) {
            self.request_memory_run_changes(&run_id);
        }
        tx.request_poll();
    }

    pub fn set_lens(&mut self, lens: Lens, tx: &mut Tx) {
        self.lens = lens;
        tx.request_poll();
    }

    /// A row of the open session, shown whole in the trajectory's inspector.
    pub fn open_row_in_trajectory(&mut self, key: String, tx: &mut Tx) {
        self.traj_selected = Some(key);
        self.set_session_tab(SessionTab::Trajectory, tx);
    }

    pub fn select_traj_row(&mut self, key: String, tx: &mut Tx) {
        self.traj_selected = Some(key);
        tx.request_poll();
    }

    /// Closing the view of a session stops watching it; the Hub keeps it.
    pub fn close_session(&mut self, tx: &mut Tx) {
        self.selected = None;
        self.traj_selected = None;
        self.traj_target = None;
        self.composer_error = None;
        self.sync_title(tx);
        tx.request_poll();
    }

    /// A rail's drag starts from the width the column had when the press landed;
    /// the gesture reports travel from the press, not from the last frame.
    pub fn begin_chat_resize(&mut self) {
        self.chat_drag_base = self.chat_width;
    }

    pub fn set_chat_width(&mut self, width: f32, tx: &mut Tx) {
        self.chat_width = width.clamp(
            crate::tokens::measure::CHAT_MIN,
            crate::tokens::measure::CHAT_MAX,
        );
        tx.request_poll();
    }

    pub fn chat_drag_base(&self) -> f32 {
        self.chat_drag_base
    }

    pub fn reset_chat_width(&mut self) {
        self.chat_width = crate::tokens::measure::CHAT;
        self.chat_drag_base = self.chat_width;
    }

    /// The sidebar's grip works like the chat rails: the drag is measured from
    /// the width at the press.
    pub fn begin_sidebar_resize(&mut self) {
        self.sidebar_drag_base = self.sidebar_width;
    }

    pub fn set_sidebar_width(&mut self, width: f32) {
        self.sidebar_width = width.round().clamp(
            crate::tokens::measure::SIDEBAR_MIN,
            crate::tokens::measure::SIDEBAR_MAX,
        );
    }

    pub fn sidebar_drag_base(&self) -> f32 {
        self.sidebar_drag_base
    }

    pub fn reset_sidebar_width(&mut self) {
        self.sidebar_width = crate::tokens::measure::SIDEBAR;
        self.sidebar_drag_base = self.sidebar_width;
    }

    /// The transcript as rows, folding long runs of uneventful tool calls
    /// unless the settings ask for every one.
    pub fn rows(&self) -> Vec<crate::model::SessionRow> {
        self.selected_data()
            .map(|data| self.rows_of(data))
            .unwrap_or_default()
    }

    pub fn rows_of(&self, data: &SessionData) -> Vec<crate::model::SessionRow> {
        data.rows(if self.settings.fold_steps {
            FOLD_FROM
        } else {
            usize::MAX
        })
    }

    pub fn set_fold_steps(&mut self, on: bool, tx: &mut Tx) {
        self.settings.fold_steps = on;
        self.save_settings();
        for data in self.data.values_mut() {
            data.structure_version = data.structure_version.wrapping_add(1);
        }
        tx.request_poll();
    }

    pub fn set_notify_sound(&mut self, on: bool) {
        self.settings.notify_sound = on;
        self.save_settings();
    }

    pub fn row_key(&self, rows: &[crate::model::SessionRow], index: usize) -> String {
        match rows.get(index) {
            Some(crate::model::SessionRow::Fold { first, .. }) => self
                .selected_data()
                .and_then(|data| data.items.get(*first))
                .map(|item| format!("fold:{}", item.id))
                .unwrap_or_else(|| format!("fold:{index}")),
            Some(crate::model::SessionRow::Item(item)) => self
                .selected_data()
                .map(|data| data.render_key(*item))
                .unwrap_or_else(|| format!("item:{index}")),
            None => format!("row:{index}"),
        }
    }

    pub fn traj_key(&self, rows: &[crate::view::trajectory::TrajRow], index: usize) -> String {
        match (rows.get(index), self.selected_data()) {
            (Some(row), Some(data)) => crate::view::trajectory::row_key(data, *row),
            (Some(row), None) => format!("{row:?}"),
            (None, _) => format!("row:{index}"),
        }
    }

    /// The inbox narrows as the person types; no key confirms a search.
    pub fn query_changed(&mut self) {
        self.inbox_dirty = true;
    }

    fn mark_inbox_dirty(&mut self) {
        self.inbox_dirty = true;
    }

    /// Inbox order is the order the person's attention moves in: what waits,
    /// what runs now, then everything else by its project. The shape lives in
    /// model.rs; this only feeds it the state it reads and remembers whether
    /// the input has changed since.
    fn rebuild_inbox(&mut self) {
        self.inbox_dirty = false;
        self.inbox = crate::model::build_inbox(
            &self.sessions,
            &self.data,
            self.inbox_query.text.trim(),
            &self.collapsed_projects,
            &|project_id| self.project_name(Some(project_id)),
        );
    }

    pub fn toggle_project(&mut self, name: String, tx: &mut Tx) {
        if !self.collapsed_projects.remove(&name) {
            self.collapsed_projects.insert(name);
        }
        self.inbox_dirty = true;
        tx.request_poll();
    }

    pub fn toggle_expanded(&mut self, key: String) {
        if !self.expanded.remove(&key) {
            self.expanded.insert(key);
        }
    }

    pub fn is_expanded(&self, key: &str) -> bool {
        self.expanded.contains(key)
    }

    pub fn toggle_turn(&mut self, turn: u32, tx: &mut Tx) {
        if !self.collapsed_turns.remove(&turn) {
            self.collapsed_turns.insert(turn);
        }
        tx.request_poll();
    }

    pub fn is_turn_collapsed(&self, turn: u32) -> bool {
        self.collapsed_turns.contains(&turn)
    }

    pub fn traj_query(&self) -> &str {
        self.traj_query.text.trim()
    }
    pub fn needs_human_count(&self) -> usize {
        self.sessions
            .iter()
            .filter(|session| {
                self.data
                    .get(&session.session_id)
                    .map(|data| data.awaiting_approval())
                    .unwrap_or_else(|| session.awaiting_approval())
            })
            .count()
    }

    /// The ops screen's data: what Memory holds and what Memory Runner did.
    pub fn request_ops(&mut self) {
        // A scene run holds its own ops data; asking a Hub would replace it
        // with whatever (or nothing) is there.
        if self.frozen_wall_now.is_some() {
            return;
        }
        self.request_memory();
        self.request_memory_runs();
        self.request_memory_cursor();
        self.request_hub_info();
    }

    fn request_hub_info(&mut self) {
        let Some(endpoints) = self.endpoints.clone() else {
            return;
        };
        if self.token.trim().is_empty() {
            return;
        }
        self.send_http(
            endpoints.http("/api/hub"),
            HttpPending::HubInfo,
            Duration::from_secs(30),
        );
    }

    /// The runner's cursor is the Hub's own record; deriving it from the last
    /// successful run would go stale exactly when a run advanced the cursor and
    /// then failed to record itself.
    fn request_memory_cursor(&mut self) {
        let Some(endpoints) = self.endpoints.clone() else {
            return;
        };
        if self.token.trim().is_empty() {
            return;
        }
        self.send_http(
            endpoints.http("/api/cursors/memory%2Fglobal"),
            HttpPending::MemoryRunCursor,
            Duration::from_secs(30),
        );
    }

    fn request_memory(&mut self) {
        if self.memory_inflight {
            return;
        }
        let Some(endpoints) = self.endpoints.clone() else {
            return;
        };
        if self.token.trim().is_empty() {
            return;
        }
        self.memory_inflight = true;
        if self
            .send_http(
                endpoints.http("/api/memory"),
                HttpPending::Memory,
                Duration::from_secs(30),
            )
            .is_none()
        {
            self.memory_inflight = false;
        }
    }

    fn request_memory_runs(&mut self) {
        if self.memory_runs_inflight {
            return;
        }
        let Some(endpoints) = self.endpoints.clone() else {
            return;
        };
        if self.token.trim().is_empty() {
            return;
        }
        self.memory_runs_inflight = true;
        if self
            .send_http(
                endpoints.http("/api/memory-runs?limit=100"),
                HttpPending::MemoryRuns,
                Duration::from_secs(30),
            )
            .is_none()
        {
            self.memory_runs_inflight = false;
        }
    }

    /// The applied Memory changes of one run. Each run id is one path segment,
    /// so it is percent-encoded whole.
    fn request_memory_run_changes(&mut self, run_id: &str) {
        if self.frozen_wall_now.is_some() {
            return;
        }
        let Some(endpoints) = self
            .endpoints
            .clone()
            .filter(|_| !self.token.trim().is_empty())
        else {
            self.memory_run_changes.insert(
                run_id.to_owned(),
                MemoryChangesState::Failed("Hub に接続されていません".to_owned()),
            );
            return;
        };
        if matches!(
            self.memory_run_changes.get(run_id),
            Some(MemoryChangesState::Loading)
        ) {
            return;
        }
        let encoded =
            percent_encoding::utf8_percent_encode(run_id, percent_encoding::NON_ALPHANUMERIC)
                .to_string();
        self.memory_run_changes
            .insert(run_id.to_owned(), MemoryChangesState::Loading);
        if self
            .send_http(
                endpoints.http(&format!("/api/memory-runs/{encoded}/changes")),
                HttpPending::MemoryRunChanges {
                    run_id: run_id.to_owned(),
                },
                Duration::from_secs(30),
            )
            .is_none()
        {
            // `send_http` already recorded the failure on the run's entry.
        }
    }

    /// The node the open chat picker lists models for.
    pub fn model_picker_node(&self) -> Option<String> {
        let session_id = self.model_picker_open.as_ref()?;
        self.data
            .get(session_id)
            .map(|data| data.summary.node_id.clone())
    }

    /// The id the local node registers under.
    pub fn local_node_id(&self) -> String {
        crate::local_node::local_node_id(&self.startup)
    }

    /// The node's model listing as last asked for, if it was.
    pub fn node_models_of(&self, node_id: &str) -> Option<&crate::model::NodeModelsState> {
        self.node_models.get(node_id)
    }

    pub fn request_node_models(&mut self, node_id: String) {
        let inflight = self.pending.values().any(
            |entry| matches!(&entry.kind, Pending::NodeModels { node_id: id } if *id == node_id),
        );
        if inflight {
            return;
        }
        let id = self.send_request(
            protocol::NODES_MODELS,
            json!({ "node_id": node_id }),
            Pending::NodeModels {
                node_id: node_id.clone(),
            },
            Some(Duration::from_secs(20)),
        );
        let state = match id {
            Some(_) => crate::model::NodeModelsState::Loading,
            None => crate::model::NodeModelsState::Failed("Hub に接続されていません".to_owned()),
        };
        self.node_models.insert(node_id, state);
    }

    fn apply_sidecar_status(&mut self, result: &Value) {
        self.sidecar.loading = false;
        match crate::sidecar::SidecarStatus::parse(result) {
            Ok(status) => self.sidecar.status = Some(status),
            Err(error) => self.sidecar.error = Some(error),
        }
    }

    fn oauth_summary(value: &Value) -> String {
        match value.get("status").and_then(Value::as_str).unwrap_or_default() {
            "ok" => match value.get("completed").and_then(Value::as_bool) {
                Some(true) => "ログインが完了しました".to_owned(),
                _ => "認証の完了を確認しています".to_owned(),
            },
            "wait" => "認証の完了を待っています".to_owned(),
            "error" => format!(
                "ログインに失敗しました: {}",
                value
                    .get("error")
                    .and_then(Value::as_str)
                    .unwrap_or("不明なエラー")
            ),
            other if !other.is_empty() => format!("認証状態: {other}"),
            _ => value.to_string(),
        }
    }

    pub fn request_sidecar_status(&mut self) {
        let node_id = self.local_node_id();
        self.sidecar.loading = true;
        self.sidecar.error = None;
        let sent = self.send_request(
            protocol::NODES_SIDECAR_STATUS,
            json!({ "node_id": node_id }),
            Pending::SidecarStatus,
            Some(Duration::from_secs(20)),
        );
        if sent.is_none() {
            self.sidecar.loading = false;
            self.sidecar.error = Some("Hub に接続されていません".to_owned());
        }
    }

    pub fn install_sidecar(&mut self) {
        let node_id = self.local_node_id();
        self.sidecar.error = None;
        self.sidecar.notice = None;
        self.sidecar.loading = true;
        let sent = self.send_request(
            protocol::NODES_SIDECAR_INSTALL,
            json!({ "node_id": node_id }),
            Pending::SidecarInstall,
            Some(Duration::from_secs(300)),
        );
        if sent.is_none() {
            self.sidecar.loading = false;
            self.sidecar.error = Some("Hub に接続されていません".to_owned());
        }
    }

    pub fn update_sidecar(&mut self) {
        let node_id = self.local_node_id();
        self.sidecar.error = None;
        self.sidecar.notice = None;
        self.sidecar.loading = true;
        let sent = self.send_request(
            protocol::NODES_SIDECAR_UPDATE,
            json!({ "node_id": node_id }),
            Pending::SidecarUpdate,
            Some(Duration::from_secs(300)),
        );
        if sent.is_none() {
            self.sidecar.loading = false;
            self.sidecar.error = Some("Hub に接続されていません".to_owned());
        }
    }

    /// Begins the normal Codex OAuth flow through the node's management API.
    pub fn start_sidecar_oauth(&mut self) {
        let node_id = self.local_node_id();
        self.sidecar.error = None;
        self.sidecar.clear_login();
        self.sidecar.oauth_busy = true;
        let sent = self.send_request(
            protocol::NODES_SIDECAR_OAUTH_START,
            json!({ "node_id": node_id, "provider": "codex" }),
            Pending::SidecarOAuthStart,
            Some(Duration::from_secs(30)),
        );
        if sent.is_none() {
            self.sidecar.oauth_busy = false;
            self.sidecar.error = Some("Hub に接続されていません".to_owned());
        }
    }

    pub fn poll_sidecar_oauth(&mut self) {
        let Some(state) = self.sidecar.oauth_state.clone() else {
            return;
        };
        let node_id = self.local_node_id();
        self.sidecar.oauth_busy = true;
        let sent = self.send_request(
            protocol::NODES_SIDECAR_OAUTH_STATUS,
            json!({ "node_id": node_id, "state": state }),
            Pending::SidecarOAuthStatus,
            Some(Duration::from_secs(20)),
        );
        if sent.is_none() {
            self.sidecar.oauth_busy = false;
            self.sidecar.error = Some("Hub に接続されていません".to_owned());
        }
    }

    pub fn submit_sidecar_redirect(&mut self) {
        let redirect = self.sidecar_redirect_input.text.trim().to_owned();
        if redirect.is_empty() {
            self.sidecar.error = Some("ブラウザで遷移した先の URL を貼り付けてください".to_owned());
            return;
        }
        let node_id = self.local_node_id();
        self.sidecar.error = None;
        self.sidecar.oauth_busy = true;
        let sent = self.send_request(
            protocol::NODES_SIDECAR_OAUTH_CALLBACK,
            json!({ "node_id": node_id, "redirect_url": redirect }),
            Pending::SidecarOAuthCallback,
            Some(Duration::from_secs(60)),
        );
        if sent.is_none() {
            self.sidecar.oauth_busy = false;
            self.sidecar.error = Some("Hub に接続されていません".to_owned());
        }
    }

    pub fn cancel_sidecar_oauth(&mut self) {
        let Some(state) = self.sidecar.oauth_state.clone() else {
            return;
        };
        let node_id = self.local_node_id();
        self.sidecar.oauth_busy = true;
        let sent = self.send_request(
            protocol::NODES_SIDECAR_OAUTH_CANCEL,
            json!({ "node_id": node_id, "state": state }),
            Pending::SidecarOAuthCancel,
            Some(Duration::from_secs(20)),
        );
        if sent.is_none() {
            self.sidecar.oauth_busy = false;
            self.sidecar.error = Some("Hub に接続されていません".to_owned());
        }
    }

    pub fn request_definitions(&mut self) {
        let Some(endpoints) = self.endpoints.clone() else {
            self.definitions.error = Some("Hub に接続されていません".to_owned());
            return;
        };
        self.definitions.loading = true;
        self.definitions.error = None;
        let sent = self.send_http(
            endpoints.http("/api/definitions"),
            HttpPending::Definitions,
            Duration::from_secs(20),
        );
        if sent.is_none() {
            self.definitions.loading = false;
        }
    }

    fn send_http_json(
        &mut self,
        method: &str,
        url: String,
        body: Option<String>,
        kind: HttpPending,
        timeout: Duration,
    ) -> Option<u64> {
        let id = self.next_id;
        self.next_id = self.next_id.wrapping_add(1);
        self.pending_http.insert(
            id,
            HttpPendingEntry {
                kind: kind.clone(),
                sent: Instant::now(),
                timeout,
            },
        );
        if let Err(error) = self
            .net
            .http_json(id, method, url, self.token.clone(), body)
        {
            self.pending_http.remove(&id);
            self.handle_http_send_failure(&kind, error);
            return None;
        }
        Some(id)
    }

    pub fn save_definition(&mut self, kind: &str) {
        let id = self.definition_id_input.text.trim().to_owned();
        let body = self.definition_json_input.text.trim().to_owned();
        if id.is_empty() || body.is_empty() {
            self.definitions.error = Some("ID と JSON を入力してください".to_owned());
            return;
        }
        if serde_json::from_str::<Value>(&body).is_err() {
            self.definitions.error = Some("JSON として読めません".to_owned());
            return;
        }
        let Some(endpoints) = self.endpoints.clone() else {
            self.definitions.error = Some("Hub に接続されていません".to_owned());
            return;
        };
        let label = if kind == "skills" {
            "スキル"
        } else {
            "MCP サーバー"
        };
        self.definitions.error = None;
        self.definitions.notice = None;
        let url = endpoints.http(&format!("/api/definitions/{kind}/{id}"));
        let sent = self.send_http_json(
            "PUT",
            url,
            Some(body),
            HttpPending::DefinitionMutation {
                notice: format!("{label}を保存しました"),
            },
            Duration::from_secs(30),
        );
        if sent.is_none() {
            self.definitions.error = Some("Hub に接続されていません".to_owned());
        }
    }

    pub fn delete_definition(&mut self, kind: &str, id: &str) {
        let Some(endpoints) = self.endpoints.clone() else {
            self.definitions.error = Some("Hub に接続されていません".to_owned());
            return;
        };
        let label = if kind == "skills" {
            "スキル"
        } else {
            "MCP サーバー"
        };
        self.definitions.error = None;
        self.definitions.notice = None;
        let url = endpoints.http(&format!("/api/definitions/{kind}/{id}"));
        let sent = self.send_http_json(
            "DELETE",
            url,
            None,
            HttpPending::DefinitionMutation {
                notice: format!("{label}を削除しました"),
            },
            Duration::from_secs(30),
        );
        if sent.is_none() {
            self.definitions.error = Some("Hub に接続されていません".to_owned());
        }
    }

    /// Picks a local skill folder and uploads its files to the Hub. The Hub
    /// stores the bytes and distributes them to every node; nothing here reads
    /// a node-local path.
    pub fn pick_skill_folder(&mut self, tx: &mut Tx) {
        tx.open_folder(
            FileDialogOptions {
                title: "スキルのフォルダを選択".to_owned(),
                ..FileDialogOptions::default()
            },
            |s: &mut AppState, result, _tx| match result {
                Ok(Some(path)) => s.upload_skill_folder(&path),
                Ok(None) => {}
                Err(error) => {
                    s.definitions.error =
                        Some(format!("フォルダ選択を開けませんでした: {}", error.0));
                }
            },
        );
    }

    fn upload_skill_folder(&mut self, folder: &Path) {
        let Some(name) = folder.file_name().and_then(|value| value.to_str()) else {
            self.definitions.error = Some("フォルダ名を読めません".to_owned());
            return;
        };
        let id: String = name
            .chars()
            .map(|character| {
                if character.is_ascii_alphanumeric() || character == '-' || character == '_' {
                    character.to_ascii_lowercase()
                } else {
                    '-'
                }
            })
            .collect();
        let id = id.trim_matches('-').to_owned();
        if id.is_empty() {
            self.definitions.error = Some("フォルダ名を ID に使えません".to_owned());
            return;
        }
        let files = match collect_definition_files(folder) {
            Ok(files) => files,
            Err(error) => {
                self.definitions.error = Some(error);
                return;
            }
        };
        let description = read_skill_description(folder);
        let body = json!({
            "name": name,
            "description": description,
            "source": "folder",
            "install_command": null,
            "files": files,
        })
        .to_string();
        let Some(endpoints) = self.endpoints.clone() else {
            self.definitions.error = Some("Hub に接続されていません".to_owned());
            return;
        };
        self.definitions.error = None;
        self.definitions.notice = None;
        let url = endpoints.http(&format!("/api/definitions/skills/{id}"));
        let sent = self.send_http_json(
            "PUT",
            url,
            Some(body),
            HttpPending::DefinitionMutation {
                notice: format!("スキル {id} をアップロードしました"),
            },
            Duration::from_secs(60),
        );
        if sent.is_none() {
            self.definitions.error = Some("Hub に接続されていません".to_owned());
        }
    }

    /// Switches the open session's model. Session-scoped on purpose: the
    /// default lives in the node's settings, edited from the settings screen.
    pub fn set_session_model(&mut self, model: String) {
        let Some(session_id) = self.model_picker_open.clone() else {
            return;
        };
        self.model_picker_open = None;
        self.set_session_config(&session_id, "model", model);
    }

    fn set_session_config(&mut self, session_id: &str, config_id: &str, value: String) {
        self.composer_error = None;
        self.send_request(
            protocol::SESSIONS_SET_CONFIG,
            json!({
                "session_id": session_id,
                "config_id": config_id,
                "value": value,
            }),
            Pending::SetConfigOption {
                session_id: session_id.to_owned(),
            },
            Some(Duration::from_secs(30)),
        );
    }

    pub fn set_node_defaults(
        &mut self,
        node_id: String,
        model: String,
        thinking_level: Option<String>,
    ) {
        let mut params = json!({ "node_id": node_id, "model": model });
        if let Some(level) = thinking_level {
            params["thinking_level"] = json!(level);
        }
        self.send_request(
            protocol::NODES_SET_DEFAULTS,
            params,
            Pending::SetDefaults { node_id },
            Some(Duration::from_secs(20)),
        );
    }

    /// Makes a chosen `provider/model-id` the local node's default. The
    /// listing is re-read after the save so the page shows what the node
    /// now holds, not what was asked for.
    pub fn choose_default_model(&mut self, model: String) {
        let node_id = self.local_node_id();
        self.set_node_defaults(node_id, model, None);
    }

    /// Opens the key-entry dialog for one provider. The key goes to the child
    /// process's stdin and nowhere else.
    pub fn open_credential_prompt(&mut self, provider: String) {
        self.credential_provider = Some(provider);
        self.credential_input = TextEdit::new("").secure();
        self.settings_error = None;
    }

    /// Runs the node's `auth set` with the typed key on stdin. The child runs
    /// against the local agent dir; the key is not written to any file here.
    pub fn submit_credential(&mut self) {
        let Some(provider) = self.credential_provider.take() else {
            return;
        };
        let key = self.credential_input.text.clone();
        self.credential_input = TextEdit::new("").secure();
        if key.trim().is_empty() {
            self.settings_error = Some("キーが空です".to_owned());
            return;
        }
        if let Err(error) = crate::local_node::run_auth_set(&provider, &key) {
            self.settings_error = Some(format!("認証を保存できませんでした: {error}"));
            return;
        }
        // The running node refreshes from disk on its next listing; ask for
        // it now so the page reflects the new credential.
        self.settings_error = None;
        let node_id = self.local_node_id();
        self.request_node_models(node_id);
    }

    pub fn cancel_credential(&mut self) {
        self.credential_provider = None;
        self.credential_input = TextEdit::new("").secure();
    }

    /// Removes a local provider's stored credential through the auth CLI.
    pub fn remove_provider_credential(&mut self, provider: String, _tx: &mut Tx) {
        if let Err(error) = crate::local_node::run_auth_remove(&provider) {
            self.settings_error = Some(format!("認証を削除できませんでした: {error}"));
            return;
        }
        self.settings_error = None;
        let node_id = self.local_node_id();
        self.request_node_models(node_id);
    }

    /// A notification click brings the session it was about to the front.
    pub fn open_from_notification(&mut self, session_id: String, tx: &mut Tx) {
        self.host.open();
        self.screen = Screen::Session;
        self.select_session(session_id, tx);
    }

    /// Tells the OS about a session that now waits for a person. Only when the
    /// window is not in front: a notification for something already on screen
    /// is noise.
    pub fn notify_needs_human(&self, session_id: &str, summary: &str) {
        if !self.settings.notify || rune_notify::app_focused() {
            return;
        }
        let title = self
            .sessions
            .iter()
            .find(|session| session.session_id == session_id)
            .map(|session| self.session_title(session))
            .unwrap_or_else(|| short_id(session_id));
        let notification =
            rune_notify::Notification::new(format!("needs-human:{session_id}"), title)
                .body(truncate(summary, 160))
                .info("session_id", session_id)
                .sound(self.settings.notify_sound);
        rune_notify::post(&notification);
    }

    pub fn project_name(&self, project_id: Option<&str>) -> Option<String> {
        let project_id = project_id?;
        self.projects
            .iter()
            .find(|project| project.project_id == project_id)
            .map(|project| project.name.clone())
            .filter(|name| !name.trim().is_empty())
    }

    pub fn node(&self, node_id: &str) -> Option<&NodeSummary> {
        self.nodes.iter().find(|node| node.node_id == node_id)
    }

    /// A session's name as every one-line place shows it (the header, the
    /// inbox row): breaks and runs of space folded to one space, so a title
    /// that begins with a blank line or holds several still reads on one line.
    pub fn session_title(&self, session: &SessionSummary) -> String {
        let one_line = |title: &str| title.split_whitespace().collect::<Vec<_>>().join(" ");
        if let Some(title) = session
            .title
            .as_deref()
            .map(one_line)
            .filter(|title| !title.is_empty())
        {
            return title;
        }
        self.data
            .get(&session.session_id)
            .map(|data| one_line(&data.display_title()))
            .filter(|title| !title.is_empty())
            .or_else(|| session.cwd.as_deref().and_then(crate::model::cwd_basename))
            .unwrap_or_else(|| short_id(&session.session_id))
    }

    pub fn toggle_fold(&mut self, first_item_id: String) {
        if let Some(data) = self.selected_data_mut() {
            data.toggle_fold(first_item_id);
        }
    }

    pub fn selected_data(&self) -> Option<&SessionData> {
        self.selected
            .as_deref()
            .and_then(|session_id| self.data.get(session_id))
    }

    pub fn selected_data_mut(&mut self) -> Option<&mut SessionData> {
        let session_id = self.selected.clone()?;
        self.data.get_mut(&session_id)
    }

    pub fn selected_summary(&self) -> Option<&SessionSummary> {
        let session_id = self.selected.as_deref()?;
        self.sessions
            .iter()
            .find(|summary| summary.session_id == session_id)
    }

    pub fn toggle_thinking(&mut self, key: String) {
        if let Some(data) = self.selected_data_mut()
            && !data.expanded_thinking.remove(&key)
        {
            data.expanded_thinking.insert(key);
        }
    }

    pub fn toggle_tool(&mut self, key: String) {
        if let Some(data) = self.selected_data_mut()
            && !data.expanded_tools.remove(&key)
        {
            data.expanded_tools.insert(key);
        }
    }

    pub fn is_thinking_open(&self, key: &str) -> bool {
        self.selected_data()
            .is_some_and(|data| data.expanded_thinking.contains(key))
    }

    pub fn is_tool_open(&self, key: &str) -> bool {
        self.selected_data()
            .is_some_and(|data| data.expanded_tools.contains(key))
    }

    pub fn clear_last_error(&mut self) {
        self.last_error = None;
    }

    /// The blank state a scene starts from. This is the runtime's own reset
    /// (a disconnected, nothing-loaded app with the settings gate off); the
    /// scene then composes its contents through the public API below.
    pub fn reset_for_scene(&mut self) {
        self.show_settings = false;
        self.connection = Connection::Ready;
        self.ws_open = true;
        self.nodes.clear();
        self.sessions.clear();
        self.projects.clear();
        self.data.clear();
        self.selected = None;
        self.auto_select = None;
        self.draft = TextEdit::new("");
        self.voice_ui.reset();
        self.voice_key.clear();
        self.voice_key_warning = None;
        self.voice_key_input = TextEdit::new("").secure();
        self.settings.voice_enabled = true;
        self.settings.voice_engine = config::VoiceEngine::Local;
        self.settings.voice_local_model = "whisper-large-v3-turbo".to_owned();
        self.settings.voice_language = None;
        self.settings.voice_cloud_url = "https://api.openai.com/v1".to_owned();
        self.settings.voice_cloud_model = "gpt-4o-mini-transcribe".to_owned();
        self.voice_cloud_url_input = TextEdit::new(self.settings.voice_cloud_url.clone());
        self.voice_cloud_model_input = TextEdit::new(self.settings.voice_cloud_model.clone());
        self.voice_language_input = TextEdit::new("");
        self.session_monitor_llm_key.clear();
        self.session_monitor_decision_key.clear();
        self.session_monitor_key_warning = None;
        self.session_monitor_key_input = TextEdit::new("").secure();
        self.settings.session_monitor_enabled = false;
        self.settings.session_monitor_type = config::SessionMonitorType::Llm;
        self.settings.session_monitor_llm_base_url.clear();
        self.settings.session_monitor_llm_model.clear();
        self.settings.session_monitor_decision_base_url.clear();
        self.settings.session_monitor_decision_model.clear();
        self.session_monitor_url_input = TextEdit::new("");
        self.session_monitor_model_input = TextEdit::new("");
        self.settings_error = None;
        self.composer_error = None;
        self.last_error = None;
        self.ops_selected = None;
        self.memory.clear();
        self.memory_error = None;
        self.memory_runs.clear();
        self.memory_run_changes.clear();
        self.memory_runner_error = None;
        self.memory_cursor = MemoryRunCursor::Unknown;
        self.new_session = None;
        self.node_models.clear();
        // A scene decides its own screen; the default is the session.
        self.screen = Screen::Session;
        self.settled = true;
    }

    /// Installs a recorded session into the state, as the network path would
    /// have. A scene uses this so its rows pass through the same model code a
    /// live session's rows do.
    pub fn install_session(
        &mut self,
        node: NodeSummary,
        project: Option<Project>,
        summary: SessionSummary,
        events: &[CanonicalEvent],
        select: bool,
    ) {
        if !self.nodes.iter().any(|item| item.node_id == node.node_id) {
            self.nodes.push(node);
        }
        if let Some(project) = project
            && !self
                .projects
                .iter()
                .any(|item| item.project_id == project.project_id)
        {
            self.projects.push(project);
        }
        let session_id = summary.session_id.clone();
        self.sessions.push(summary.clone());
        let mut data = SessionData::from_summary(summary);
        for event in events {
            data.apply_event(event);
        }
        data.loaded = true;
        data.subscribed = true;
        data.loading = false;
        self.data.insert(session_id.clone(), data);
        if select {
            self.selected = Some(session_id);
        }
    }

    /// Shows a streaming reply on the selected session, as a live turn would.
    pub fn show_streaming_reply(&mut self) {
        if let Some(data) = self.selected_data_mut() {
            data.running = true;
            data.apply_stream(&json!({
                "kind": "text",
                "text": "日本語のストリーミング応答を確認しています。"
            }));
            data.apply_stream(&json!({
                "kind": "thought",
                "text": "まず既存の方針とイベント列を照合します。"
            }));
        }
    }

    /// Raises a pending permission approval request on the selected session.
    pub fn show_pending_permission(&mut self, perm: crate::model::PendingPermission) {
        if let Some(data) = self.selected_data_mut() {
            data.pending_permissions.push(perm);
            data.summary.status = "awaiting_approval".to_owned();
        }
    }

    pub fn on_reopen(&mut self, _has_visible: bool, _tx: &mut Tx) -> bool {
        self.host.open();
        true
    }

    pub fn on_close(&mut self, tx: &mut Tx) {
        // A tray-less keep-running app would become invisible. The builder only
        // uses keep_running when the tray exists; this is the final guard for a
        // tray that disappears or failed after construction.
        if self.tray.is_none() {
            tx.quit();
        }
    }

    pub fn on_quit(&mut self, _tx: &mut Tx) {
        // A crash is covered by KILL_ON_JOB_CLOSE; this is the cooperative path.
        if let Some(node) = self.local_node.take() {
            node.stop();
        }
        // Do not join a worker that may be inside a blocking DNS/connect call;
        // the process is exiting and Drop asks it to stop.
        self.voice.shutdown();
        self.net.stop();
        self.tray = None;
        if self.mode.single_instance() {
            rune::release_instance();
        }
    }
}

fn image_mime(path: &Path) -> Option<&'static str> {
    match path
        .extension()
        .and_then(|extension| extension.to_str())
        .map(str::to_ascii_lowercase)
        .as_deref()
    {
        Some("png") => Some("image/png"),
        Some("jpg") | Some("jpeg") => Some("image/jpeg"),
        Some("gif") => Some("image/gif"),
        Some("webp") => Some("image/webp"),
        _ => None,
    }
}

/// A pasted image has no path of its own, so its name stands in for one in the
/// prompt's `<file name="…">` line.
fn clipboard_image_attachment(image: &ClipboardImage, ordinal: u64) -> ComposerAttachment {
    let name = format!("貼り付け画像-{ordinal}.png");
    ComposerAttachment {
        path: name.clone(),
        name,
        kind: AttachmentKind::Image {
            data: base64_encode(image.png()),
            mime_type: "image/png".to_owned(),
        },
    }
}

/// Reads a file as the first half of Pi's `@path` argument: an image becomes
/// an image block, anything else its text under `<file name="…">`.
fn read_attachment(path: &Path) -> Result<ComposerAttachment, String> {
    let display = path.display().to_string();
    let metadata =
        std::fs::metadata(path).map_err(|error| format!("{display}: 読み取れません ({error})"))?;
    if !metadata.is_file() {
        return Err(format!("{display}: ファイルではありません"));
    }
    if metadata.len() > MAX_ATTACHMENT_BYTES {
        return Err(format!(
            "{display}: 大きすぎます（{} MB まで）",
            MAX_ATTACHMENT_BYTES / (1024 * 1024)
        ));
    }
    let bytes =
        std::fs::read(path).map_err(|error| format!("{display}: 読み取れません ({error})"))?;
    let name = path
        .file_name()
        .and_then(|name| name.to_str())
        .unwrap_or("file")
        .to_owned();
    let kind = match image_mime(path) {
        Some(mime_type) => AttachmentKind::Image {
            data: base64_encode(&bytes),
            mime_type: mime_type.to_owned(),
        },
        None => AttachmentKind::Text(String::from_utf8_lossy(&bytes).into_owned()),
    };
    Ok(ComposerAttachment {
        path: display,
        name,
        kind,
    })
}

/// The prompt Pi's own `@file` arguments produce: text files become
/// `<file name="…">` blocks in the user text, images become image blocks
/// beside it. `<file>` blocks at the end keep a slash command on the first line.
fn compose_prompt(text: &str, attachments: &[ComposerAttachment]) -> (String, Vec<Value>) {
    let mut body = text.to_owned();
    let mut images = Vec::new();
    for attachment in attachments {
        match &attachment.kind {
            AttachmentKind::Text(content) => {
                if !body.is_empty() {
                    body.push('\n');
                }
                body.push_str(&format!(
                    "<file name=\"{}\">\n{content}\n</file>",
                    attachment.path
                ));
            }
            AttachmentKind::Image { data, mime_type } => {
                if !body.is_empty() {
                    body.push('\n');
                }
                body.push_str(&format!("<file name=\"{}\"></file>", attachment.path));
                images.push(json!({
                    "type": "image",
                    "data": data,
                    "mimeType": mime_type,
                }));
            }
        }
    }
    let mut blocks = vec![json!({ "type": "text", "text": body })];
    blocks.extend(images);
    (body, blocks)
}

fn base64_encode(bytes: &[u8]) -> String {
    const ALPHABET: &[u8; 64] = b"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/";
    let mut out = String::with_capacity(bytes.len().div_ceil(3) * 4);
    for chunk in bytes.chunks(3) {
        let first = chunk[0];
        let second = chunk.get(1).copied().unwrap_or(0);
        let third = chunk.get(2).copied().unwrap_or(0);
        out.push(ALPHABET[(first >> 2) as usize] as char);
        out.push(ALPHABET[(((first & 0b11) << 4) | (second >> 4)) as usize] as char);
        out.push(if chunk.len() > 1 {
            ALPHABET[(((second & 0b1111) << 2) | (third >> 6)) as usize] as char
        } else {
            '='
        });
        out.push(if chunk.len() > 2 {
            ALPHABET[(third & 0b111111) as usize] as char
        } else {
            '='
        });
    }
    out
}

/// Insert a transcript where the caret is. Clicking the microphone may move
/// focus off the text area, but `TextEdit` keeps the caret; a selection is
/// replaced, as typing would do.
fn insert_at_caret(draft: &mut TextEdit, text: &str) -> bool {
    let text = text.trim();
    if text.is_empty() {
        return false;
    }
    let selection = draft.anchor != draft.focus;
    let mut insert = String::new();
    if !selection {
        let caret = draft.focus.min(draft.text.len());
        let before = draft
            .text
            .get(..caret)
            .and_then(|value| value.chars().next_back());
        if before.is_some_and(|value| !value.is_whitespace()) {
            insert.push(' ');
        }
        insert.push_str(text);
        let after = draft
            .text
            .get(caret..)
            .and_then(|value| value.chars().next());
        if after.is_some_and(|value| !value.is_whitespace()) {
            insert.push(' ');
        }
    } else {
        insert.push_str(text);
    }
    draft.insert(&insert);
    true
}

impl std::fmt::Debug for AppState {
    fn fmt(&self, f: &mut std::fmt::Formatter<'_>) -> std::fmt::Result {
        f.debug_struct("AppState")
            .field("connection", &self.connection)
            .field("selected", &self.selected)
            .field("sessions", &self.sessions.len())
            .finish()
    }
}

/// Reads a picked folder into the Hub definition's file list. Paths are
/// relative to the folder and use forward slashes; the Hub computes digests.
fn collect_definition_files(root: &Path) -> Result<Vec<Value>, String> {
    let mut out = Vec::new();
    let mut stack = vec![root.to_path_buf()];
    let mut total: u64 = 0;
    while let Some(dir) = stack.pop() {
        let entries = std::fs::read_dir(&dir).map_err(|error| format!("{}: {error}", dir.display()))?;
        for entry in entries {
            let entry = entry.map_err(|error| error.to_string())?;
            let path = entry.path();
            let metadata = entry.metadata().map_err(|error| error.to_string())?;
            if metadata.is_dir() {
                stack.push(path);
            } else if metadata.is_file() {
                if metadata.len() > 4 * 1024 * 1024 {
                    return Err(format!("ファイルが大きすぎます: {}", path.display()));
                }
                total += metadata.len();
                if total > 16 * 1024 * 1024 {
                    return Err("フォルダが大きすぎます（16MB まで）".to_owned());
                }
                if out.len() >= 200 {
                    return Err("ファイル数が多すぎます（200 まで）".to_owned());
                }
                let bytes = std::fs::read(&path).map_err(|error| error.to_string())?;
                let relative = path.strip_prefix(root).map_err(|error| error.to_string())?;
                let relative = relative.to_string_lossy().replace('\\', "/");
                out.push(json!({ "path": relative, "content_base64": base64_encode(&bytes) }));
            }
        }
    }
    Ok(out)
}

/// Reads the description line from SKILL.md's front matter, when present.
fn read_skill_description(root: &Path) -> String {
    let Ok(text) = std::fs::read_to_string(root.join("SKILL.md")) else {
        return String::new();
    };
    for line in text.lines().take(30) {
        if let Some(value) = line.strip_prefix("description:") {
            return value.trim().to_owned();
        }
    }
    String::new()
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn a_transcript_lands_at_the_caret_with_one_separator() {
        let mut draft = TextEdit::new("hello");
        draft.anchor = 5;
        draft.focus = 5;
        assert!(insert_at_caret(&mut draft, "world"));
        assert_eq!(draft.text, "hello world");

        let mut draft = TextEdit::new("helloworld");
        draft.anchor = 5;
        draft.focus = 5;
        assert!(insert_at_caret(&mut draft, "there"));
        assert_eq!(draft.text, "hello there world");
    }

    #[test]
    fn a_transcript_replaces_a_selection_and_empty_text_is_not_inserted() {
        let mut draft = TextEdit::new("keep this");
        draft.anchor = 0;
        draft.focus = 4;
        assert!(insert_at_caret(&mut draft, "use"));
        assert_eq!(draft.text, "use this");

        let mut draft = TextEdit::new("same");
        draft.anchor = 4;
        draft.focus = 4;
        assert!(!insert_at_caret(&mut draft, "   "));
        assert_eq!(draft.text, "same");
    }

    #[test]
    fn base64_matches_the_standard_alphabet_and_padding() {
        assert_eq!(base64_encode(b""), "");
        assert_eq!(base64_encode(b"f"), "Zg==");
        assert_eq!(base64_encode(b"fo"), "Zm8=");
        assert_eq!(base64_encode(b"foo"), "Zm9v");
        assert_eq!(base64_encode(b"foobar"), "Zm9vYmFy");
    }

    #[test]
    fn a_text_file_becomes_pis_file_block_and_an_image_a_block() {
        let attachments = vec![
            ComposerAttachment {
                path: "C:/work/notes.md".to_owned(),
                name: "notes.md".to_owned(),
                kind: AttachmentKind::Text("hello".to_owned()),
            },
            ComposerAttachment {
                path: "C:/work/shot.png".to_owned(),
                name: "shot.png".to_owned(),
                kind: AttachmentKind::Image {
                    data: "aGVsbG8=".to_owned(),
                    mime_type: "image/png".to_owned(),
                },
            },
        ];
        let (body, blocks) = compose_prompt("read these", &attachments);
        assert_eq!(
            body,
            "read these\n<file name=\"C:/work/notes.md\">\nhello\n</file>\n<file name=\"C:/work/shot.png\"></file>"
        );
        assert_eq!(blocks[0], json!({ "type": "text", "text": body }));
        assert_eq!(
            blocks[1],
            json!({
                "type": "image",
                "data": "aGVsbG8=",
                "mimeType": "image/png"
            })
        );
    }

    #[test]
    fn a_pasted_image_gets_a_name_and_a_png_block() {
        let png = [
            &b"\x89PNG\r\n\x1a\n\0\0\0\rIHDR"[..],
            &[0, 0, 0, 2, 0, 0, 0, 3],
        ]
        .concat();
        let image = ClipboardImage::from_png(png.clone()).expect("a 2 by 3 PNG header");
        let attachment = clipboard_image_attachment(&image, 1);
        assert_eq!(attachment.name, "貼り付け画像-1.png");
        assert_eq!(attachment.path, attachment.name);
        let AttachmentKind::Image { data, mime_type } = &attachment.kind else {
            panic!("a pasted image is an image block");
        };
        let expected = base64_encode(&png);
        assert_eq!(data, &expected);
        assert_eq!(mime_type, "image/png");

        let (body, blocks) = compose_prompt("what is this?", &[attachment]);
        assert_eq!(
            body,
            "what is this?\n<file name=\"貼り付け画像-1.png\"></file>"
        );
        assert_eq!(
            blocks[1],
            json!({ "type": "image", "data": expected, "mimeType": "image/png" })
        );
    }

    #[test]
    fn a_skill_folder_is_read_into_relative_encoded_files() {
        let root = std::env::temp_dir().join(format!("pinest-skill-{}", std::process::id()));
        let nested = root.join("references");
        std::fs::create_dir_all(&nested).expect("create fixture dirs");
        std::fs::write(
            root.join("SKILL.md"),
            "---\nname: review\ndescription: Review changes\n---\nBody",
        )
        .expect("write SKILL.md");
        std::fs::write(nested.join("notes.txt"), "notes").expect("write notes");
        let files = collect_definition_files(&root).expect("collect files");
        assert_eq!(files.len(), 2);
        let paths: Vec<&str> = files
            .iter()
            .filter_map(|file| file["path"].as_str())
            .collect();
        assert!(paths.contains(&"SKILL.md"));
        assert!(paths.contains(&"references/notes.txt"));
        assert_eq!(read_skill_description(&root), "Review changes");
        let _ = std::fs::remove_dir_all(&root);
    }
}
