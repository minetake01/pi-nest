//! Application state, protocol flow and polling.
//!
//! The Hub contract is frozen: history comes from HTTP `/api/events` first,
//! then `_hub/sessions.subscribe` with the last event id. Canonical events are
//! the transcript; `session/update` only drives a transient live overlay.

use std::collections::HashMap;
use std::time::{Duration, Instant};

use rune::{AppHandle, TextEdit, Tray, Tx, Waker};
use serde_json::{Value, json};

use crate::config::{self, HubEndpoints, StartupConfig};
use crate::local_node::{LocalNodeHandle, LocalNodeStatus, NodeConfig};
use crate::model::{
    CanonicalEvent, NeedsHumanInfo, NodeSummary, Project, SessionData, SessionSummary, short_id,
    truncate,
};
use crate::net::{NetEvent, NetHandle};
use crate::protocol;
use crate::run_mode::RunMode;

const PAGE_SIZE: usize = 500;
const SESSION_POLL: f64 = 3.0;
const NODE_POLL: f64 = 10.0;
const PROJECT_POLL: f64 = 60.0;

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Connection {
    Disconnected,
    Connecting,
    Initializing,
    Ready,
    Error(String),
}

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
    Resume {
        session_id: String,
        retry_prompt: Option<String>,
    },
}

struct PendingEntry {
    kind: Pending,
    sent: Instant,
    timeout: Option<Duration>,
}

enum HttpPending {
    HistoryPage {
        session_id: String,
        generation: u64,
    },
    Projects,
    Blob {
        session_id: String,
        event_id: String,
        sha256: String,
    },
}

struct HttpPendingEntry {
    kind: HttpPending,
    sent: Instant,
    timeout: Duration,
}

pub struct NewSessionDialog {
    pub node_id: Option<String>,
    pub project_id: Option<String>,
    pub custom_path: TextEdit,
    pub error: Option<String>,
    pub creating: bool,
    pub use_custom: bool,
}

pub struct EvidenceDetail {
    pub event_id: String,
    pub quote: String,
}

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
    pub node_filter: Option<String>,
    pub draft: TextEdit,
    pub composer_error: Option<String>,
    pub pane: rune_kit::PaneState,
    pub show_silent: bool,
    pub show_thinking: bool,
    pub new_session: Option<NewSessionDialog>,
    pub evidence: Option<EvidenceDetail>,
    pub toast: Option<(String, String)>,
    pub last_error: Option<String>,
    pub now: f64,
    next_sessions_poll: f64,
    next_nodes_poll: f64,
    next_projects_poll: f64,
    auto_select: Option<String>,
    explicit_session_missing: bool,
    pub fixture: bool,
    pub settled: bool,
    pub status_note: Option<String>,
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
        let endpoints = config::endpoints(&hub_url, startup.ws_url.as_deref()).ok();
        let token = startup.token.clone().unwrap_or_default();
        let show_settings = token.trim().is_empty();
        let local_node_status = if mode.verification {
            LocalNodeStatus::Disabled("検証モード".to_owned())
        } else if mode.no_local_node {
            LocalNodeStatus::Disabled("--no-local-node".to_owned())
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
            node_filter: None,
            draft: TextEdit::new(""),
            composer_error: None,
            pane: rune_kit::PaneState::new(308.0),
            show_silent: startup.show_silent,
            show_thinking: false,
            new_session: None,
            evidence: None,
            toast: None,
            last_error: tray_error,
            now: 0.0,
            next_sessions_poll: 0.0,
            next_nodes_poll: 0.0,
            next_projects_poll: 0.0,
            auto_select: startup.session_id.clone(),
            explicit_session_missing: false,
            fixture: false,
            settled: false,
            status_note: None,
        }
    }

    pub fn setup(&mut self, waker: Waker) {
        self.net.set_waker(waker.clone());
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
        self.start_local_node();
        if !self.fixture && !self.startup.no_connect {
            self.connect_now();
        }
        self.refresh_tray();
    }

    pub fn on_ready(&mut self, tx: &mut Tx) {
        if self.fixture || self.startup.no_connect {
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
        let endpoints = match config::endpoints(&hub_url, self.startup.ws_url.as_deref()) {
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
        self.status_note = None;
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
                data.load_generation = data.load_generation.wrapping_add(1);
            }
        }
        self.net.start(endpoints.ws_url, token);
        true
    }

    fn start_local_node(&mut self) {
        if !self.mode.local_node() {
            self.local_node_status = if self.mode.verification {
                LocalNodeStatus::Disabled("検証モード".to_owned())
            } else {
                LocalNodeStatus::Disabled("--no-local-node".to_owned())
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
        if !self.mode.local_node() {
            return;
        }
        if let Some(node) = &self.local_node {
            node.restart();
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
        config::save_settings(&hub_url, self.selected.as_deref());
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
    }

    pub fn close_settings(&mut self) {
        if !self.token.trim().is_empty() {
            self.show_settings = false;
        }
    }

    pub fn ws_ready(&self) -> bool {
        self.connection == Connection::Ready
    }

    pub fn poll(&mut self, now: f64, tx: &mut Tx) -> bool {
        self.now = now;
        let mut changed = false;

        for event in self.net.drain() {
            changed |= self.handle_net_event(event, tx);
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
            let wait = (self.next_sessions_poll - now).clamp(0.05, SESSION_POLL);
            tx.wake_after(Duration::from_secs_f64(wait));
        }

        self.settled = self.is_settled();
        changed
    }

    pub fn is_settled(&self) -> bool {
        if self.fixture {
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
            .is_some_and(|data| data.loaded && !data.loading && !data.has_offloaded())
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
                    self.connection = Connection::Error(format!("Authentication failed: {reason}"));
                    self.show_settings = true;
                    self.connect_error = Some(
                        "The Hub rejected this token. Check the token or use a hub:ui token."
                            .to_owned(),
                    );
                } else {
                    self.connection = Connection::Connecting;
                    self.status_note = Some(format!("Reconnecting: {reason}"));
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
                    &format!("Method not supported by this UI: {method}"),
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
                    self.connection = Connection::Error("Invalid initialize response".to_owned());
                    self.show_settings = true;
                    return true;
                }
                self.connection = Connection::Ready;
                self.status_note = None;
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
                        dialog.error = Some("Hub returned no session_id".to_owned());
                    }
                    return true;
                };
                let session_id = session_id.to_owned();
                self.new_session = None;
                self.sessions_inflight = false;
                self.next_sessions_poll = self.now;
                self.select_session(session_id, tx);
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
                    .get("stopReason")
                    .and_then(Value::as_str)
                    .unwrap_or("end_turn")
                    .to_owned();
                self.status_note = None;
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.pending_prompt = None;
                    data.remove_pending_user(&text, false);
                    data.finish_turn();
                    if stop_reason == "cancelled" {
                        self.status_note = Some("Turn cancelled".to_owned());
                    } else if stop_reason == "max_tokens" {
                        self.status_note = Some("Turn stopped at the token limit".to_owned());
                    } else if stop_reason == "refusal" {
                        self.status_note = Some("The model refused the turn".to_owned());
                    }
                    let _ = text;
                }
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
            Pending::Resume {
                session_id,
                retry_prompt,
            } => {
                self.status_note = None;
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.error = None;
                }
                if let Some(text) = retry_prompt {
                    self.send_prompt_text(&session_id, text, tx);
                }
                self.next_sessions_poll = self.now;
                true
            }
        }
    }

    fn handle_rpc_error(&mut self, kind: Pending, error: protocol::RpcError, tx: &mut Tx) -> bool {
        let message = error.message.clone();
        if error.is_auth() {
            self.connection = Connection::Error("Token lacks hub:ui scope".to_owned());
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
                    data.error = Some(format!("Could not subscribe: {message}"));
                }
            }
            Pending::Prompt { session_id, text } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.pending_prompt = None;
                    data.remove_pending_user(&text, false);
                    data.running = false;
                    data.summary.status = if data.summary.needs_human {
                        "needs_human".to_owned()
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
                            "Another client is running this session; steering is available."
                                .to_owned(),
                        );
                    }
                    -32002 | -32011 => {
                        self.start_resume(&session_id, Some(text), tx);
                    }
                    -32022..=-32020 => {
                        self.composer_error = Some(
                            "The session was taken over by another node. Refresh and try again."
                                .to_owned(),
                        );
                        self.next_sessions_poll = self.now;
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
                self.composer_error = Some(format!("Steering failed: {message}"));
                self.restore_draft(&text);
            }
            Pending::Resume { session_id, .. } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.error = Some(format!("Resume failed: {message}"));
                }
                self.composer_error = Some(format!("Resume failed: {message}"));
            }
            Pending::Initialize => {
                self.connection = Connection::Error(message.clone());
                self.show_settings = true;
                self.connect_error = Some(message);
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
            Pending::Resume { session_id, .. } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.error = Some("Connection lost while resuming".to_owned());
                }
            }
            _ => {}
        }
    }

    fn handle_notification(&mut self, method: &str, params: &Value, tx: &mut Tx) -> bool {
        match method {
            protocol::EVENT_NOTIFICATION => {
                let Some(event_value) = params.get("event") else {
                    return false;
                };
                let Ok(event) = serde_json::from_value::<CanonicalEvent>(event_value.clone())
                else {
                    self.last_error = Some("Malformed _hub/event payload".to_owned());
                    return true;
                };
                self.apply_event(event, tx)
            }
            protocol::SESSION_UPDATE => {
                let Some(session_id) = params.get("sessionId").and_then(Value::as_str) else {
                    return false;
                };
                let Some(update) = params.get("update") else {
                    return false;
                };
                let data = self.ensure_data(session_id);
                data.apply_update(update);
                true
            }
            protocol::PROXY_EVENT => {
                let Some(session_id) = params.get("session_id").and_then(Value::as_str) else {
                    return false;
                };
                let data = self.ensure_data(session_id);
                data.apply_proxy_notification(params);
                true
            }
            protocol::PROXY_NEEDS_HUMAN => {
                let Some(session_id) = params.get("session_id").and_then(Value::as_str) else {
                    return false;
                };
                let data = self.ensure_data(session_id);
                data.apply_needs_human_notification(params);
                true
            }
            _ => false,
        }
    }

    fn apply_event(&mut self, event: CanonicalEvent, tx: &mut Tx) -> bool {
        let session_id = event.session_id.clone();
        let show_silent = self.show_silent;
        let data = self.ensure_data(&session_id);
        data.apply_event(&event, show_silent);
        if event.kind == "needs_human"
            && let Some(info) =
                crate::model::parse_needs_human(&event.payload, Some(event.event_id.clone()))
        {
            data.banner = Some(info);
        }
        if event.kind == "session_end" {
            self.next_sessions_poll = self.now;
        }
        self.request_blobs(&session_id);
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
                    self.last_error = Some(format!("Session {wanted} was not found"));
                    if let Some(first) = self.sessions.first() {
                        self.auto_select = Some(first.session_id.clone());
                    }
                }
            } else if let Some(first) = self.sessions.first() {
                self.auto_select = Some(first.session_id.clone());
            }
        }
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
        self.composer_error = None;
        self.status_note = None;
        self.ensure_data(&session_id);
        self.sync_title(tx);
        if let Some(endpoints) = self.endpoints.clone() {
            config::save_settings(&endpoints.http_base, Some(&session_id));
        }
        self.ensure_loaded(&session_id);
        self.draft.focused = true;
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
            data.error = Some("Hub URL is not configured".to_owned());
            return;
        };
        if self.token.trim().is_empty() {
            data.error = Some("Hub token is not configured".to_owned());
            return;
        }
        data.loading = true;
        data.error = None;
        data.live.clear();
        data.clear_offloaded();
        data.load_generation = data.load_generation.wrapping_add(1);
        let generation = data.load_generation;
        self.request_history_page(session_id, generation, None, &endpoints);
    }

    fn request_history_page(
        &mut self,
        session_id: &str,
        generation: u64,
        after: Option<String>,
        endpoints: &HubEndpoints,
    ) {
        let mut url = match url::Url::parse(&endpoints.http("/api/events")) {
            Ok(url) => url,
            Err(error) => {
                if let Some(data) = self.data.get_mut(session_id) {
                    data.loading = false;
                    data.error = Some(format!("Invalid Hub URL: {error}"));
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
        let id = self.next_id;
        self.next_id = self.next_id.wrapping_add(1);
        self.pending_http.insert(
            id,
            HttpPendingEntry {
                kind: HttpPending::HistoryPage {
                    session_id: session_id.to_owned(),
                    generation,
                },
                sent: Instant::now(),
                timeout: Duration::from_secs(60),
            },
        );
        if let Err(error) = self.net.http_get(id, url.to_string(), self.token.clone()) {
            self.pending_http.remove(&id);
            if let Some(data) = self.data.get_mut(session_id) {
                data.loading = false;
                data.error = Some(error);
            }
        }
    }

    /// Fetches the canonical entries whose payload was offloaded to a blob.
    /// The placeholder item is replaced in place, so transcript order does not
    /// depend on when the fetch completes.
    fn request_blobs(&mut self, session_id: &str) {
        let Some(endpoints) = self.endpoints.clone() else {
            return;
        };
        if self.token.trim().is_empty() {
            return;
        }
        loop {
            let Some(request) = self
                .data
                .get_mut(session_id)
                .and_then(SessionData::next_blob_request)
            else {
                return;
            };
            let id = self.next_id;
            self.next_id = self.next_id.wrapping_add(1);
            // The Hub matches one path segment and decodes it, so the slashes
            // in `events/<session>/<sha256>.json` must be percent-encoded.
            let encoded: String = percent_encoding::utf8_percent_encode(
                &request.key,
                percent_encoding::NON_ALPHANUMERIC,
            )
            .to_string();
            self.pending_http.insert(
                id,
                HttpPendingEntry {
                    kind: HttpPending::Blob {
                        session_id: session_id.to_owned(),
                        event_id: request.event_id.clone(),
                        sha256: request.sha256.clone(),
                    },
                    sent: Instant::now(),
                    timeout: Duration::from_secs(120),
                },
            );
            let url = endpoints.http(&format!("/api/blobs/{encoded}"));
            if let Err(error) = self.net.http_get(id, url, self.token.clone()) {
                self.pending_http.remove(&id);
                self.fail_blob(session_id, &request.event_id, error);
            }
        }
    }

    fn fail_blob(&mut self, session_id: &str, event_id: &str, error: String) {
        if let Some(data) = self.data.get_mut(session_id)
            && data.drop_blob(event_id)
        {
            data.error = Some(format!("Offloaded entry could not be loaded: {error}"));
        }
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
        let id = self.next_id;
        self.next_id = self.next_id.wrapping_add(1);
        self.pending_http.insert(
            id,
            HttpPendingEntry {
                kind: HttpPending::Projects,
                sent: Instant::now(),
                timeout: Duration::from_secs(30),
            },
        );
        if let Err(error) =
            self.net
                .http_get(id, endpoints.http("/api/projects"), self.token.clone())
        {
            self.pending_http.remove(&id);
            self.projects_inflight = false;
            self.last_error = Some(error);
        }
    }

    fn send_initialize(&mut self) {
        let params = json!({
            "protocolVersion": 1,
            "clientCapabilities": {},
            "clientInfo": { "name": "PiNest", "version": env!("CARGO_PKG_VERSION") }
        });
        if self
            .send_request(
                protocol::INITIALIZE,
                params,
                Pending::Initialize,
                Some(Duration::from_secs(15)),
            )
            .is_none()
        {
            self.connection = Connection::Error("Could not send initialize".to_owned());
            self.show_settings = true;
            self.connect_error = Some("The WebSocket closed before initialize".to_owned());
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
            self.last_error = Some(format!("{method}: WebSocket is not connected"));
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
                        data.error = Some("Event history timed out".to_owned());
                    }
                }
                HttpPending::Projects => {
                    self.projects_inflight = false;
                    self.last_error = Some("projects request timed out".to_owned());
                }
                HttpPending::Blob {
                    session_id,
                    event_id,
                    ..
                } => {
                    self.fail_blob(&session_id, &event_id, "timed out".to_owned());
                }
            }
        }
    }

    fn timeout_pending(&mut self, kind: Pending) {
        match kind {
            Pending::Sessions => {
                self.sessions_inflight = false;
                self.last_error = Some("sessions.list timed out".to_owned());
            }
            Pending::Nodes => {
                self.nodes_inflight = false;
                self.last_error = Some("nodes.list timed out".to_owned());
            }
            Pending::Create => {
                if let Some(dialog) = self.new_session.as_mut() {
                    dialog.creating = false;
                    dialog.error =
                        Some("Session creation timed out; refresh before retrying.".to_owned());
                }
            }
            Pending::Prompt { session_id, .. } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.pending_prompt = None;
                    data.running = true;
                }
                self.last_error =
                    Some("The prompt timed out. Cancel or wait for the turn.".to_owned());
            }
            Pending::Steering { session_id, .. } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.pending_steer = None;
                }
                self.last_error = Some("Steering timed out".to_owned());
            }
            Pending::Resume { session_id, .. } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.error = Some("Resume timed out".to_owned());
                }
            }
            Pending::Subscribe { session_id } => {
                if let Some(data) = self.data.get_mut(&session_id) {
                    data.subscribing = false;
                    data.error = Some("Subscribe timed out".to_owned());
                }
            }
            Pending::Initialize => {
                self.connection = Connection::Error("initialize timed out".to_owned());
                self.show_settings = true;
                self.connect_error = Some("The Hub did not answer initialize".to_owned());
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
            self.connection = Connection::Error("Authentication failed".to_owned());
            self.show_settings = true;
            self.connect_error = Some("The Hub rejected this token (401/403).".to_owned());
            return true;
        }
        match pending {
            HttpPending::Blob {
                session_id,
                event_id,
                sha256,
            } => {
                let fetched = match (status, body) {
                    (200, Ok(bytes)) if crate::model::blob_digest_matches(&bytes, &sha256) => {
                        serde_json::from_slice::<Value>(&bytes)
                            .map_err(|error| format!("blob is not a session entry: {error}"))
                    }
                    (200, Ok(_)) => {
                        Err("stored bytes do not match the recorded SHA-256".to_owned())
                    }
                    (200, Err(error)) => Err(error),
                    (status, _) => Err(format!("HTTP {status}")),
                };
                let entry = match fetched {
                    Ok(entry) => entry,
                    Err(error) => {
                        self.fail_blob(&session_id, &event_id, error);
                        return true;
                    }
                };
                let Some(data) = self.data.get_mut(&session_id) else {
                    return false;
                };
                let rendered = data.resolve_blob(&event_id, &entry);
                if rendered && self.selected.as_deref() == Some(session_id.as_str()) {
                    self.sync_title(tx);
                }
                rendered
            }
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
            HttpPending::HistoryPage {
                session_id,
                generation,
            } => {
                let Some(data) = self.data.get_mut(&session_id) else {
                    return false;
                };
                if data.load_generation != generation {
                    return false;
                }
                if status != 200 {
                    data.loading = false;
                    data.error = Some(format!("Event history failed with HTTP {status}"));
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
                        data.error = Some(format!("Event history is not JSON: {error}"));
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
                    data.apply_event(&event, self.show_silent);
                }
                if count >= PAGE_SIZE {
                    let after = data.last_event_id.clone();
                    let Some(endpoints) = self.endpoints.clone() else {
                        data.loading = false;
                        data.error = Some("Hub URL disappeared".to_owned());
                        return true;
                    };
                    self.request_history_page(&session_id, generation, after, &endpoints);
                } else {
                    data.loaded = true;
                    data.loading = false;
                    let cursor = data.last_event_id.clone();
                    self.request_blobs(&session_id);
                    self.ensure_subscribed(&session_id, cursor);
                    if self.selected.as_deref() == Some(session_id.as_str()) {
                        self.sync_title(tx);
                    }
                }
                true
            }
        }
    }

    pub fn send_current(&mut self, tx: &mut Tx) {
        let text = self.draft.text.trim().to_owned();
        if text.is_empty() {
            return;
        }
        let Some(session_id) = self.selected.clone() else {
            self.composer_error = Some("Select a session first".to_owned());
            return;
        };
        let Some(data) = self.data.get(&session_id) else {
            return;
        };
        if data.closed {
            self.composer_error = Some("This session is closed (read-only)".to_owned());
            return;
        }
        if !self.ws_ready() {
            self.composer_error = Some("The Hub is not connected".to_owned());
            return;
        }
        let running = data.running || data.summary.status == "active";
        if running {
            self.send_steer_text(&session_id, text, tx);
        } else {
            self.send_prompt_text(&session_id, text, tx);
        }
    }

    fn send_prompt_text(&mut self, session_id: &str, text: String, tx: &mut Tx) {
        let data = self.ensure_data(session_id);
        data.derive_title(&text);
        data.clear_needs_human();
        data.summary.needs_human = false;
        data.summary.status = "active".to_owned();
        data.push_pending_user(text.clone(), false);
        data.running = true;
        self.draft = TextEdit::new("");
        self.draft.focused = true;
        self.composer_error = None;
        let params = json!({
            "sessionId": session_id,
            "prompt": [{ "type": "text", "text": text }]
        });
        let id = self.send_request(
            protocol::SESSION_PROMPT,
            params,
            Pending::Prompt {
                session_id: session_id.to_owned(),
                text: text.clone(),
            },
            None,
        );
        if id.is_none() {
            if let Some(data) = self.data.get_mut(session_id) {
                data.remove_pending_user(&text, false);
                data.running = false;
            }
            self.restore_draft(&text);
        } else if let Some(data) = self.data.get_mut(session_id) {
            data.pending_prompt = id;
            self.sync_title(tx);
        }
    }

    fn send_steer_text(&mut self, session_id: &str, text: String, tx: &mut Tx) {
        let data = self.ensure_data(session_id);
        data.clear_needs_human();
        data.summary.needs_human = false;
        data.summary.status = "active".to_owned();
        data.push_pending_user(text.clone(), true);
        self.draft = TextEdit::new("");
        self.draft.focused = true;
        self.composer_error = None;
        let params = json!({
            "session_id": session_id,
            "actor": "user",
            "content": text,
            "evidence": []
        });
        let id = self.send_request(
            protocol::SESSION_STEERING,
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

    pub fn cancel_turn(&mut self) {
        let Some(session_id) = self.selected.clone() else {
            return;
        };
        if !self.ws_ready() {
            return;
        }
        let message =
            protocol::notification(protocol::SESSION_CANCEL, json!({ "sessionId": session_id }));
        if let Err(error) = self.net.send_ws(&message) {
            self.composer_error = Some(error);
            return;
        }
        if let Some(data) = self.data.get_mut(&session_id) {
            data.cancelling = true;
            data.running = true;
        }
        self.status_note = Some("Cancelling…".to_owned());
    }

    fn start_resume(&mut self, session_id: &str, retry_prompt: Option<String>, tx: &mut Tx) {
        let Some(data) = self.data.get(session_id) else {
            return;
        };
        if data.closed {
            self.composer_error = Some("This session is closed (read-only)".to_owned());
            return;
        }
        if data.running || data.summary.status == "active" {
            self.composer_error =
                Some("Cannot resume while the session has an active turn".to_owned());
            return;
        }
        let Some(cwd) = data.cwd.clone() else {
            self.composer_error = Some("Session has no cwd; cannot resume".to_owned());
            return;
        };
        let node_hint = self.choose_node_for_cwd(session_id, &cwd);
        let mut params = json!({
            "sessionId": session_id,
            "cwd": cwd,
            "mcpServers": []
        });
        if let Some(node_id) = node_hint {
            params["_meta"] = json!({ "pi-nest/node_id": node_id });
        }
        let id = self.send_request(
            protocol::SESSION_RESUME,
            params,
            Pending::Resume {
                session_id: session_id.to_owned(),
                retry_prompt,
            },
            Some(Duration::from_secs(180)),
        );
        if id.is_none() {
            if let Some(data) = self.data.get_mut(session_id) {
                data.error = Some("Could not send resume".to_owned());
            }
        } else {
            self.status_note = Some("Resuming the session on a node…".to_owned());
        }
        let _ = tx;
    }

    fn choose_node_for_cwd(&self, session_id: &str, cwd: &str) -> Option<String> {
        let normalized = normalize_path(cwd);
        let candidates: Vec<&NodeSummary> = self
            .nodes
            .iter()
            .filter(|node| node.online)
            .filter(|node| {
                node.projects.iter().any(|project| {
                    project
                        .local_path
                        .as_deref()
                        .is_some_and(|path| normalize_path(path) == normalized)
                })
            })
            .collect();
        if candidates.len() == 1 {
            return Some(candidates[0].node_id.clone());
        }
        self.data
            .get(session_id)
            .map(|data| data.summary.node_id.clone())
            .filter(|node_id| candidates.iter().any(|node| node.node_id == *node_id))
    }

    pub fn resume_selected(&mut self, tx: &mut Tx) {
        let Some(session_id) = self.selected.clone() else {
            return;
        };
        self.start_resume(&session_id, None, tx);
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

    pub fn open_new_session(&mut self) {
        let node = self.nodes.iter().find(|node| node.online);
        let node_id = node.map(|node| node.node_id.clone());
        let project_id = node.and_then(|node| {
            node.projects
                .iter()
                .find(|project| project.local_path.is_some())
                .map(|project| project.project_id.clone())
        });
        self.new_session = Some(NewSessionDialog {
            node_id,
            project_id,
            custom_path: TextEdit::new(""),
            error: None,
            creating: false,
            use_custom: false,
        });
    }

    pub fn create_session(&mut self) {
        let Some(dialog) = self.new_session.as_mut() else {
            return;
        };
        let Some(node_id) = dialog.node_id.clone() else {
            dialog.error = Some("Select an online node".to_owned());
            return;
        };
        let project_id = dialog.project_id.clone();
        let custom = dialog.custom_path.text.trim().to_owned();
        let mut params = json!({ "node_id": node_id });
        match (dialog.use_custom, project_id) {
            (false, Some(project_id)) => {
                params["project_id"] = Value::String(project_id);
            }
            _ => {
                if custom.is_empty() {
                    dialog.error = Some("Enter an absolute path or choose a project".to_owned());
                    return;
                }
                params["local_path"] = Value::String(custom);
            }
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
            dialog.error = Some("The Hub is not connected".to_owned());
        }
    }

    pub fn set_node_filter(&mut self, node_id: Option<String>, tx: &mut Tx) {
        self.node_filter = node_id;
        tx.request_poll();
    }

    pub fn set_show_silent(&mut self, on: bool, tx: &mut Tx) {
        self.show_silent = on;
        for data in self.data.values_mut() {
            data.structure_version = data.structure_version.wrapping_add(1);
        }
        tx.request_poll();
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

    pub fn visible_sessions(&self) -> Vec<&SessionSummary> {
        self.sessions
            .iter()
            .filter(|session| {
                self.node_filter
                    .as_deref()
                    .is_none_or(|node_id| session.node_id == node_id)
            })
            .collect()
    }

    pub fn session_title(&self, session: &SessionSummary) -> String {
        self.data
            .get(&session.session_id)
            .map(SessionData::display_title)
            .or_else(|| session.cwd.as_deref().and_then(crate::model::cwd_basename))
            .unwrap_or_else(|| short_id(&session.session_id))
    }

    pub fn session_subtitle(&self, session: &SessionSummary) -> String {
        let project = self
            .project_name(session.project_id.as_deref())
            .unwrap_or_else(|| "global".to_owned());
        let cwd = session
            .cwd
            .as_deref()
            .map(|cwd| truncate(cwd, 64))
            .unwrap_or_else(|| "no cwd".to_owned());
        format!("{project} · {cwd}")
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

    pub fn open_evidence(&mut self, event_id: String, quote: String) {
        self.evidence = Some(EvidenceDetail { event_id, quote });
    }

    pub fn insert_composer_text(&mut self, text: &str) {
        self.draft = TextEdit::new(text);
        self.draft.focused = true;
        self.composer_error = None;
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
        self.show_thinking
            || self
                .selected_data()
                .is_some_and(|data| data.expanded_thinking.contains(key))
    }

    pub fn is_tool_open(&self, key: &str) -> bool {
        self.selected_data()
            .is_some_and(|data| data.expanded_tools.contains(key))
    }

    pub fn dismiss_toast(&mut self) {
        self.toast = None;
    }

    pub fn clear_last_error(&mut self) {
        self.last_error = None;
    }

    pub fn reset_fixture(&mut self) {
        self.fixture = true;
        self.show_settings = false;
        self.connection = Connection::Ready;
        self.ws_open = true;
        self.nodes.clear();
        self.sessions.clear();
        self.projects.clear();
        self.data.clear();
        self.selected = None;
        self.node_filter = None;
        self.auto_select = None;
        self.draft = TextEdit::new("");
        self.composer_error = None;
        self.last_error = None;
        self.toast = None;
        self.evidence = None;
        self.new_session = None;
        self.status_note = None;
        self.settled = true;
    }

    pub fn install_fixture(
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
            data.apply_event(event, self.show_silent);
            if event.kind == "needs_human"
                && let Some(info) =
                    crate::model::parse_needs_human(&event.payload, Some(event.event_id.clone()))
            {
                data.banner = Some(info);
            }
        }
        data.loaded = true;
        data.subscribed = true;
        data.loading = false;
        self.data.insert(session_id.clone(), data);
        if select {
            self.selected = Some(session_id);
        }
    }

    pub fn mark_running_fixture(&mut self, _text: String) {
        if let Some(data) = self.selected_data_mut() {
            data.running = true;
            data.apply_update(&json!({
                "sessionUpdate": "agent_message_chunk",
                "messageId": "live-1",
                "content": { "type": "text", "text": "日本語のストリーミング応答を確認しています。" }
            }));
            data.apply_update(&json!({
                "sessionUpdate": "agent_thought_chunk",
                "content": { "type": "text", "text": "まず既存の方針とイベント列を照合します。" }
            }));
        }
    }

    pub fn set_banner_fixture(&mut self, info: NeedsHumanInfo) {
        if let Some(data) = self.selected_data_mut() {
            data.needs_human = true;
            data.banner = Some(info);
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
        self.net.stop();
        self.tray = None;
        if self.mode.single_instance() {
            rune::release_instance();
        }
    }
}

fn normalize_path(path: &str) -> String {
    path.replace('\\', "/").trim_end_matches('/').to_lowercase()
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
