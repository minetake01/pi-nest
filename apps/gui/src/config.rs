//! Startup sources and Hub endpoint normalization.
//!
//! Precedence: CLI > environment > `~/.pi-nest/runtime-env.json` > saved
//! settings. The token is never written to the JSON config; it goes to the OS
//! credential store through `rune::Credentials`.

use std::env;
use std::fs;
use std::path::{Path, PathBuf};

use serde_json::{Value, json};

const SERVICE: &str = "dev.pinest.gui";
const TOKEN_ACCOUNT: &str = "hub-token";
/// The cloud speech key lives under its own service: Rune keeps one item per
/// service, so writing it to `SERVICE` would replace the Hub UI token.
const VOICE_SERVICE: &str = "dev.pinest.gui.voice";
const VOICE_KEY_ACCOUNT: &str = "cloud-api-key";
/// Session Monitor keys get their own services as well: Rune keeps one item
/// per service, and the two model types need separate keys.
const SESSION_MONITOR_LLM_SERVICE: &str = "dev.pinest.gui.session-monitor.llm";
const SESSION_MONITOR_LLM_ACCOUNT: &str = "llm-api-key";
const SESSION_MONITOR_DECISION_SERVICE: &str = "dev.pinest.gui.session-monitor.decision";
const SESSION_MONITOR_DECISION_ACCOUNT: &str = "decision-api-key";
const DEFAULT_HUB_URL: &str = "http://127.0.0.1:8080";

#[derive(Clone, Default)]
pub struct StartupConfig {
    pub hub_url: Option<String>,
    pub token: Option<String>,
    pub node_token: Option<String>,
    pub node_id: Option<String>,
    pub node_state_dir: Option<String>,
    pub observer_mode: Option<String>,
    pub observer_model: Option<String>,
    pub approval_mode: Option<String>,
    pub guard_allow: Option<String>,
    pub repo_root: Option<String>,
    pub node_bin: Option<String>,
    pub session_id: Option<String>,
    /// The cloud speech key, read from the OS credential store. It never
    /// enters `Settings` or the JSON file.
    pub voice_key: Option<String>,
    pub voice_key_warning: Option<String>,
    /// Session Monitor keys, read from their own credential-store entries.
    /// They never enter `Settings` or the JSON file.
    pub session_monitor_llm_key: Option<String>,
    pub session_monitor_decision_key: Option<String>,
    pub session_monitor_key_warning: Option<String>,
    /// The session was named at launch, not remembered from the last one: a
    /// named session that is missing is an error to say, a remembered one is
    /// simply gone.
    pub session_requested: bool,
    pub show_silent: bool,
    pub no_connect: bool,
    pub token_store_warning: Option<String>,
    /// Which source gave the Hub URL and the UI token: the settings screen
    /// says where a value it shows came from, since a higher source wins over
    /// what is saved there.
    pub hub_url_source: Source,
    pub token_source: Source,
    /// What the settings screen saves, as it was at launch.
    pub settings: Settings,
}

/// Where a setting's value came from, highest precedence first.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Source {
    Cli,
    Env,
    RuntimeEnv,
    Saved,
    #[default]
    Default,
}

impl Source {
    pub fn label(self) -> &'static str {
        match self {
            Source::Cli => "起動オプション",
            Source::Env => "環境変数",
            Source::RuntimeEnv => "~/.pi-nest/runtime-env.json",
            Source::Saved => "この設定画面",
            Source::Default => "既定値",
        }
    }
}

/// Where the composer sends recorded audio. `Local` runs one of the models in
/// `voice::LOCAL_MODELS` on this machine; `Cloud` posts the clip to an
/// OpenAI-compatible `/audio/transcriptions` endpoint.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum VoiceEngine {
    #[default]
    Local,
    Cloud,
}

impl VoiceEngine {
    pub fn label(self) -> &'static str {
        match self {
            VoiceEngine::Local => "ローカル",
            VoiceEngine::Cloud => "OpenAI 互換クラウド",
        }
    }
}

/// Which model Session Monitor asks. Each type has its own endpoint, model and
/// credential-store entry; only the chosen type is handed to the local node.
#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, serde::Serialize, serde::Deserialize)]
#[serde(rename_all = "snake_case")]
pub enum SessionMonitorType {
    #[default]
    Llm,
    Decision,
}

impl SessionMonitorType {
    pub fn label(self) -> &'static str {
        match self {
            SessionMonitorType::Llm => "LLM",
            SessionMonitorType::Decision => "判断モデル",
        }
    }

    pub fn env_value(self) -> &'static str {
        match self {
            SessionMonitorType::Llm => "llm",
            SessionMonitorType::Decision => "decision",
        }
    }

    fn service(self) -> &'static str {
        match self {
            SessionMonitorType::Llm => SESSION_MONITOR_LLM_SERVICE,
            SessionMonitorType::Decision => SESSION_MONITOR_DECISION_SERVICE,
        }
    }

    fn account(self) -> &'static str {
        match self {
            SessionMonitorType::Llm => SESSION_MONITOR_LLM_ACCOUNT,
            SessionMonitorType::Decision => SESSION_MONITOR_DECISION_ACCOUNT,
        }
    }
}

/// What the settings screen keeps between launches, in `gui-config.json`.
/// Every field is written each time; a field the file does not have yet (one
/// a newer build added) takes its default, so a new setting never costs the
/// person the ones they already chose. A field of the wrong type still fails
/// the read.
#[derive(Clone, Debug, PartialEq, serde::Serialize, serde::Deserialize)]
#[serde(default)]
pub struct Settings {
    pub hub_url: Option<String>,
    pub session_id: Option<String>,
    /// What the composer's microphone does. The model ids name entries in
    /// `voice::LOCAL_MODELS`; the cloud values are one OpenAI-compatible
    /// endpoint, and its key lives in the OS credential store, never here.
    pub voice_enabled: bool,
    pub voice_engine: VoiceEngine,
    pub voice_local_model: String,
    pub voice_language: Option<String>,
    pub voice_cloud_url: String,
    pub voice_cloud_model: String,
    /// The local PiNest node: whether the app runs one, and how its observer
    /// assists memory recall; an unset mode or model leaves it to runtime-env.json.
    pub local_node: bool,
    pub observer_mode: Option<String>,
    /// The observer model; unset uses the node default.
    pub observer_model: Option<String>,
    /// Session Monitor: the local node reads these at start. Whichever type is
    /// chosen uses its own endpoint and model; its API key lives in the OS
    /// credential store, never here.
    pub session_monitor_enabled: bool,
    pub session_monitor_type: SessionMonitorType,
    pub session_monitor_llm_base_url: String,
    pub session_monitor_llm_model: String,
    pub session_monitor_decision_base_url: String,
    pub session_monitor_decision_model: String,
    /// Display and notification preferences.
    pub show_silent: bool,
    /// Runs of uneventful tool calls collapse into one row.
    pub fold_steps: bool,
    pub notify: bool,
    pub notify_sound: bool,
}

impl Default for Settings {
    fn default() -> Self {
        Settings {
            hub_url: None,
            session_id: None,
            voice_enabled: true,
            voice_engine: VoiceEngine::Local,
            voice_local_model: "whisper-large-v3-turbo".to_owned(),
            voice_language: None,
            voice_cloud_url: "https://api.openai.com/v1".to_owned(),
            voice_cloud_model: "gpt-4o-mini-transcribe".to_owned(),
            local_node: true,
            observer_mode: None,
            observer_model: None,
            session_monitor_enabled: false,
            session_monitor_type: SessionMonitorType::Llm,
            session_monitor_llm_base_url: String::new(),
            session_monitor_llm_model: String::new(),
            session_monitor_decision_base_url: String::new(),
            session_monitor_decision_model: String::new(),
            show_silent: false,
            fold_steps: true,
            notify: true,
            notify_sound: true,
        }
    }
}

impl Settings {
    pub fn session_monitor_base_url(&self, kind: SessionMonitorType) -> &str {
        match kind {
            SessionMonitorType::Llm => &self.session_monitor_llm_base_url,
            SessionMonitorType::Decision => &self.session_monitor_decision_base_url,
        }
    }

    pub fn session_monitor_model(&self, kind: SessionMonitorType) -> &str {
        match kind {
            SessionMonitorType::Llm => &self.session_monitor_llm_model,
            SessionMonitorType::Decision => &self.session_monitor_decision_model,
        }
    }

    pub fn set_session_monitor_connection(
        &mut self,
        kind: SessionMonitorType,
        base_url: String,
        model: String,
    ) {
        match kind {
            SessionMonitorType::Llm => {
                self.session_monitor_llm_base_url = base_url;
                self.session_monitor_llm_model = model;
            }
            SessionMonitorType::Decision => {
                self.session_monitor_decision_base_url = base_url;
                self.session_monitor_decision_model = model;
            }
        }
    }
}

impl StartupConfig {
    pub fn session_monitor_key(&self, kind: SessionMonitorType) -> Option<&str> {
        match kind {
            SessionMonitorType::Llm => self.session_monitor_llm_key.as_deref(),
            SessionMonitorType::Decision => self.session_monitor_decision_key.as_deref(),
        }
    }
}

#[derive(Clone, Debug)]
pub struct HubEndpoints {
    pub http_base: String,
    pub ws_url: String,
}

impl HubEndpoints {
    pub fn http(&self, path: &str) -> String {
        format!("{}{}", self.http_base, path)
    }
}

pub fn load_startup() -> StartupConfig {
    let cli = cli_args();
    let runtime = read_runtime_env();
    let settings = read_settings();

    let (hub_url, hub_url_source) = first_of([
        (cli.hub_url.clone(), Source::Cli),
        (env_string("PI_NEST_HUB_URL"), Source::Env),
        (runtime_hub_url(&runtime), Source::RuntimeEnv),
        (settings.hub_url.clone(), Source::Saved),
    ]);
    let (stored_token, token_store_warning) = read_stored_token();
    let (voice_key, voice_key_warning) = read_voice_key();
    let (session_monitor_llm_key, llm_key_warning) =
        read_session_monitor_key(SessionMonitorType::Llm);
    let (session_monitor_decision_key, decision_key_warning) =
        read_session_monitor_key(SessionMonitorType::Decision);
    let (token, token_source) = first_of([
        (cli.token.clone(), Source::Cli),
        (env_string("PI_NEST_UI_TOKEN"), Source::Env),
        (runtime_ui_token(&runtime), Source::RuntimeEnv),
        (stored_token, Source::Saved),
    ]);

    // Only an HTTP URL is a connection source now. A `ws_url` left in an old
    // runtime-env.json is ignored; the Hub URL alone decides both endpoints.
    StartupConfig {
        hub_url: hub_url.or_else(|| Some(DEFAULT_HUB_URL.to_owned())),
        token,
        node_token: cli
            .node_token
            .clone()
            .or_else(|| env_string("PI_NEST_NODE_TOKEN"))
            .or_else(|| runtime_node_token(&runtime)),
        node_id: cli
            .node_id
            .clone()
            .or_else(|| env_string("PI_NEST_NODE_ID"))
            .or_else(|| runtime_string(&runtime, &["nodeId", "node_id"])),
        node_state_dir: env_string("PI_NEST_NODE_STATE_DIR")
            .or_else(|| runtime_string(&runtime, &["nodeStateDir", "node_state_dir"])),
        // What the settings screen chose wins over the file it was seeded from.
        observer_mode: settings
            .observer_mode
            .clone()
            .or_else(|| runtime_string(&runtime, &["observerMode", "observer_mode"])),
        observer_model: settings
            .observer_model
            .clone()
            .or_else(|| runtime_string(&runtime, &["observerModel", "observer_model"])),
        approval_mode: env_string("PI_NEST_NODE_APPROVAL_MODE")
            .or_else(|| runtime_string(&runtime, &["approvalMode", "approval_mode"])),
        guard_allow: env_string("PI_NEST_NODE_GUARD_ALLOW")
            .or_else(|| runtime_string(&runtime, &["guardAllow", "guard_allow"])),
        repo_root: cli
            .repo_root
            .clone()
            .or_else(|| env_string("PI_NEST_REPO_ROOT"))
            .or_else(|| runtime_string(&runtime, &["repoRoot", "repo_root"])),
        node_bin: cli
            .node_bin
            .clone()
            .or_else(|| env_string("PI_NEST_NODE_BIN"))
            .or_else(|| runtime_string(&runtime, &["nodeBin", "node_bin"])),
        session_requested: cli.session_id.is_some()
            || runtime_string(&runtime, &["session_id", "sessionId"]).is_some(),
        session_id: cli
            .session_id
            .clone()
            .or_else(|| runtime_string(&runtime, &["session_id", "sessionId"]))
            .or_else(|| settings.session_id.clone()),
        voice_key,
        voice_key_warning,
        session_monitor_llm_key,
        session_monitor_decision_key,
        session_monitor_key_warning: llm_key_warning.or(decision_key_warning),
        show_silent: cli.show_silent
            || env_flag("PI_NEST_SHOW_SILENT")
            || runtime_bool(&runtime, &["show_silent", "showSilent"])
            || settings.show_silent,
        no_connect: cli.no_connect || env_flag("PI_NEST_NO_CONNECT"),
        token_store_warning,
        hub_url_source,
        token_source,
        settings,
    }
}

/// The first value present, and which source gave it.
fn first_of<const N: usize>(sources: [(Option<String>, Source); N]) -> (Option<String>, Source) {
    sources
        .into_iter()
        .find_map(|(value, source)| value.map(|value| (Some(value), source)))
        .unwrap_or((None, Source::Default))
}

#[derive(Default)]
struct CliArgs {
    hub_url: Option<String>,
    token: Option<String>,
    node_token: Option<String>,
    node_id: Option<String>,
    repo_root: Option<String>,
    node_bin: Option<String>,
    session_id: Option<String>,
    show_silent: bool,
    no_connect: bool,
}

fn cli_args() -> CliArgs {
    let mut args = CliArgs::default();
    let extra = rune::tooling::extra_args();
    let mut index = 0;
    while index < extra.len() {
        let item = extra[index].as_str();
        let mut next = || {
            index += 1;
            extra.get(index).map(String::as_str)
        };
        match item {
            "--hub-url" => args.hub_url = next().map(str::to_owned),
            "--token" => args.token = next().map(str::to_owned),
            "--node-token" => args.node_token = next().map(str::to_owned),
            "--node-id" => args.node_id = next().map(str::to_owned),
            "--repo-root" => args.repo_root = next().map(str::to_owned),
            "--node-bin" => args.node_bin = next().map(str::to_owned),
            "--session" => args.session_id = next().map(str::to_owned),
            "--show-silent" | "--proxy-debug" => args.show_silent = true,
            "--no-connect" => args.no_connect = true,
            _ => {}
        }
        index += 1;
    }
    args
}

fn env_string(name: &str) -> Option<String> {
    env::var(name)
        .ok()
        .map(|value| value.trim().to_owned())
        .filter(|value| !value.is_empty())
}

fn env_flag(name: &str) -> bool {
    env::var(name)
        .ok()
        .is_some_and(|value| matches!(value.trim(), "1" | "true" | "TRUE" | "yes"))
}

fn home_dir() -> Option<PathBuf> {
    env::var_os("USERPROFILE")
        .map(PathBuf::from)
        .or_else(|| env::var_os("HOME").map(PathBuf::from))
}

fn saved_config_path() -> Option<PathBuf> {
    env::var_os("APPDATA")
        .map(PathBuf::from)
        .map(|dir| dir.join("PiNest").join("gui-config.json"))
        .or_else(|| {
            home_dir().map(|home| home.join(".config").join("PiNest").join("gui-config.json"))
        })
}

fn read_json(path: &Path) -> Option<Value> {
    let text = fs::read_to_string(path).ok()?;
    serde_json::from_str(&text).ok()
}

fn read_runtime_env() -> Value {
    runtime_env_path()
        .as_deref()
        .and_then(read_json)
        .unwrap_or(Value::Null)
}

fn runtime_string(value: &Value, names: &[&str]) -> Option<String> {
    names.iter().find_map(|name| {
        value
            .get(*name)
            .and_then(Value::as_str)
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .map(str::to_owned)
    })
}

fn runtime_hub_url(value: &Value) -> Option<String> {
    runtime_string(value, &["hubUrl", "hub_url", "PI_NEST_HUB_URL"]).or_else(|| {
        value
            .get("port")
            .and_then(Value::as_u64)
            .filter(|port| (1..=65535).contains(port))
            .map(|port| format!("http://127.0.0.1:{port}"))
    })
}

fn runtime_ui_token(value: &Value) -> Option<String> {
    runtime_string(value, &["token", "ui_token", "uiToken", "PI_NEST_UI_TOKEN"]).or_else(|| {
        value
            .get("tokens")
            .and_then(Value::as_object)
            .and_then(|tokens| tokens.get("ui"))
            .and_then(Value::as_str)
            .map(str::trim)
            .filter(|token| !token.is_empty())
            .map(str::to_owned)
    })
}

fn runtime_node_token(value: &Value) -> Option<String> {
    // `PI_NEST_HUB_TOKEN` is deliberately not a fallback: that name is the
    // Hub's server-side token list, and reading it here once sent the wrong
    // credential to the node.
    runtime_string(value, &["nodeToken", "node_token", "PI_NEST_NODE_TOKEN"]).or_else(|| {
        value
            .get("tokens")
            .and_then(Value::as_object)
            .and_then(|tokens| tokens.get("node"))
            .and_then(Value::as_str)
            .map(str::trim)
            .filter(|token| !token.is_empty())
            .map(str::to_owned)
    })
}

fn runtime_bool(value: &Value, names: &[&str]) -> bool {
    names
        .iter()
        .any(|name| value.get(*name).and_then(Value::as_bool).unwrap_or(false))
}

/// The saved settings, or the defaults when there are none yet. A file that
/// exists but does not parse is set aside rather than half-read, and the
/// defaults stand until the screen saves again.
fn read_settings() -> Settings {
    let Some(path) = saved_config_path() else {
        return Settings::default();
    };
    let Ok(text) = fs::read_to_string(&path) else {
        return Settings::default();
    };
    match serde_json::from_str::<Settings>(&text) {
        Ok(settings) => settings,
        Err(error) => {
            eprintln!(
                "pinest-gui: {} is not the settings shape ({error}); using defaults",
                path.display()
            );
            Settings::default()
        }
    }
}

pub fn settings_path() -> Option<PathBuf> {
    saved_config_path()
}

/// Where the node's bootstrap settings live; the guard policy is saved here.
pub fn runtime_env_path() -> Option<PathBuf> {
    home_dir().map(|home| home.join(".pi-nest").join("runtime-env.json"))
}

/// Persists the guard policy to the runtime-env file the node reads at start.
/// It is policy, not display preference, so it lives beside the node's other
/// bootstrap settings rather than in the window's config file.
pub fn save_approval_policy(
    approval_mode: &Option<String>,
    guard_allow: &Option<String>,
) -> Result<(), String> {
    let path = runtime_env_path().ok_or_else(|| "保存先 (home) が決まりません".to_owned())?;
    let mut value: Value = fs::read_to_string(&path)
        .ok()
        .and_then(|text| serde_json::from_str(&text).ok())
        .unwrap_or_else(|| json!({}));
    if !value.is_object() {
        value = json!({});
    }
    match approval_mode {
        Some(mode) => value["approvalMode"] = json!(mode),
        None => {
            value.as_object_mut().map(|o| o.remove("approvalMode"));
        }
    }
    match guard_allow {
        Some(allow) => value["guardAllow"] = json!(allow),
        None => {
            value.as_object_mut().map(|o| o.remove("guardAllow"));
        }
    }
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent).map_err(|e| format!("{}: {e}", parent.display()))?;
    }
    fs::write(
        &path,
        serde_json::to_string_pretty(&value).unwrap_or_default(),
    )
    .map_err(|e| format!("{}: {e}", path.display()))
}

/// The agent dir the local node should use, as the auth CLI reads it. The
/// runtime-env file may name one; otherwise the node's default applies.
pub fn agent_dir_override() -> Option<String> {
    let runtime = read_runtime_env();
    runtime_string(
        &runtime,
        &["agentDir", "agent_dir", "PI_NEST_NODE_AGENT_DIR"],
    )
}

fn read_stored_token() -> (Option<String>, Option<String>) {
    let credentials = rune::credentials::Credentials::system();
    match credentials.read(SERVICE) {
        Ok(Some(credential)) => (
            Some(
                String::from_utf8_lossy(credential.secret())
                    .trim()
                    .to_owned(),
            )
            .filter(|token| !token.is_empty()),
            None,
        ),
        Ok(None) => (None, None),
        Err(error) => (None, Some(format!("資格情報ストアを使えません: {error}"))),
    }
}

pub fn store_token(token: &str) -> Result<(), String> {
    let credentials = rune::credentials::Credentials::system();
    credentials
        .write(SERVICE, TOKEN_ACCOUNT, token.as_bytes())
        .map_err(|error| format!("トークンを保存できませんでした: {error}"))
}

pub fn forget_token() -> Result<(), String> {
    let credentials = rune::credentials::Credentials::system();
    credentials
        .delete(SERVICE)
        .map_err(|error| format!("トークンを削除できませんでした: {error}"))
}

fn read_voice_key() -> (Option<String>, Option<String>) {
    let credentials = rune::credentials::Credentials::system();
    match credentials.read(VOICE_SERVICE) {
        Ok(Some(credential)) => (
            Some(
                String::from_utf8_lossy(credential.secret())
                    .trim()
                    .to_owned(),
            )
            .filter(|key| !key.is_empty()),
            None,
        ),
        Ok(None) => (None, None),
        Err(error) => (
            None,
            Some(format!("音声入力の資格情報ストアを使えません: {error}")),
        ),
    }
}

pub fn store_voice_key(key: &str) -> Result<(), String> {
    let credentials = rune::credentials::Credentials::system();
    credentials
        .write(VOICE_SERVICE, VOICE_KEY_ACCOUNT, key.as_bytes())
        .map_err(|error| format!("音声入力の API キーを保存できませんでした: {error}"))
}

pub fn forget_voice_key() -> Result<(), String> {
    let credentials = rune::credentials::Credentials::system();
    credentials
        .delete(VOICE_SERVICE)
        .map_err(|error| format!("音声入力の API キーを削除できませんでした: {error}"))
}

fn read_session_monitor_key(kind: SessionMonitorType) -> (Option<String>, Option<String>) {
    let credentials = rune::credentials::Credentials::system();
    match credentials.read(kind.service()) {
        Ok(Some(credential)) => (
            Some(
                String::from_utf8_lossy(credential.secret())
                    .trim()
                    .to_owned(),
            )
            .filter(|key| !key.is_empty()),
            None,
        ),
        Ok(None) => (None, None),
        Err(error) => (
            None,
            Some(format!(
                "セッション監視（{}）の資格情報ストアを使えません: {error}",
                kind.label()
            )),
        ),
    }
}

pub fn store_session_monitor_key(kind: SessionMonitorType, key: &str) -> Result<(), String> {
    let credentials = rune::credentials::Credentials::system();
    credentials
        .write(kind.service(), kind.account(), key.as_bytes())
        .map_err(|error| {
            format!(
                "セッション監視（{}）の API キーを保存できませんでした: {error}",
                kind.label()
            )
        })
}

pub fn forget_session_monitor_key(kind: SessionMonitorType) -> Result<(), String> {
    let credentials = rune::credentials::Credentials::system();
    credentials.delete(kind.service()).map_err(|error| {
        format!(
            "セッション監視（{}）の API キーを削除できませんでした: {error}",
            kind.label()
        )
    })
}

/// A Session Monitor endpoint must be a usable HTTP(S) URL and name a model;
/// the provider is free-form because both are typed by the person.
pub fn validate_session_monitor_connection(
    kind: SessionMonitorType,
    base_url: &str,
    model: &str,
) -> Result<(), String> {
    let base_url = base_url.trim();
    if base_url.is_empty() {
        return Err(format!("{} のベース URL を入力してください", kind.label()));
    }
    let url = url::Url::parse(base_url).map_err(|_| {
        format!(
            "{} のベース URL が不正です。http:// または https:// の URL を入力してください",
            kind.label()
        )
    })?;
    if !matches!(url.scheme(), "http" | "https") || url.host_str().is_none() {
        return Err(format!(
            "{} のベース URL は http:// または https:// の URL を入力してください",
            kind.label()
        ));
    }
    if model.trim().is_empty() {
        return Err(format!("{} のモデル ID を入力してください", kind.label()));
    }
    Ok(())
}

pub fn validate_session_monitor_api_key(
    kind: SessionMonitorType,
    api_key: Option<&str>,
) -> Result<(), String> {
    if api_key.map(str::trim).unwrap_or("").is_empty() {
        return Err(format!("{} の API キーを保存してください", kind.label()));
    }
    Ok(())
}

/// Where the GUI keeps data too large for the settings file: downloaded
/// speech runtimes and models. `PI_NEST_DATA_DIR` overrides it for tests and
/// for a user who keeps models on another disk.
pub fn data_dir() -> PathBuf {
    if let Some(dir) = env_string("PI_NEST_DATA_DIR") {
        return PathBuf::from(dir);
    }
    #[cfg(target_os = "windows")]
    {
        if let Some(local) = env::var_os("LOCALAPPDATA") {
            return PathBuf::from(local).join("PiNest");
        }
    }
    #[cfg(target_os = "macos")]
    {
        if let Some(home) = home_dir() {
            return home
                .join("Library")
                .join("Application Support")
                .join("PiNest");
        }
    }
    if let Some(xdg) = env::var_os("XDG_DATA_HOME") {
        return PathBuf::from(xdg).join("PiNest");
    }
    home_dir()
        .map(|home| home.join(".local").join("share").join("PiNest"))
        .unwrap_or_else(|| PathBuf::from(".pinest"))
}

pub fn voice_dir() -> PathBuf {
    data_dir().join("voice")
}

pub fn save_settings(settings: &Settings) -> Result<(), String> {
    let path = saved_config_path().ok_or_else(|| "設定の保存先がありません".to_owned())?;
    if let Some(parent) = path.parent() {
        fs::create_dir_all(parent).map_err(|error| format!("{}: {error}", parent.display()))?;
    }
    let text = serde_json::to_string_pretty(settings).map_err(|error| error.to_string())?;
    fs::write(&path, text).map_err(|error| format!("{}: {error}", path.display()))
}

pub fn endpoints(hub_url: &str) -> Result<HubEndpoints, String> {
    let trimmed = hub_url.trim().trim_end_matches('/');
    if trimmed.is_empty() {
        return Err("Hub URL が空です".to_owned());
    }
    let with_scheme = if trimmed.contains("://") {
        trimmed.to_owned()
    } else {
        format!("http://{trimmed}")
    };
    let url =
        url::Url::parse(&with_scheme).map_err(|error| format!("Hub URL が不正です: {error}"))?;
    let scheme = url.scheme();
    let (http_base, ws_url) = match scheme {
        "http" | "https" => {
            let mut base = url.clone();
            let path = base.path().trim_end_matches('/');
            if path.ends_with("/ws") {
                let trimmed_path = path.trim_end_matches("/ws").to_owned();
                base.set_path(if trimmed_path.is_empty() {
                    "/"
                } else {
                    &trimmed_path
                });
            }
            let mut ws = base.clone();
            let ws_scheme = if scheme == "https" { "wss" } else { "ws" };
            ws.set_scheme(ws_scheme)
                .map_err(|_| "WebSocket の URL を作れませんでした".to_owned())?;
            let base_path = ws.path().trim_end_matches('/').to_owned();
            ws.set_path(&format!("{base_path}/ws"));
            (trim_base(base), ws.to_string())
        }
        "ws" | "wss" => {
            let mut http = url.clone();
            http.set_scheme(if scheme == "wss" { "https" } else { "http" })
                .map_err(|_| "HTTP の URL を作れませんでした".to_owned())?;
            let path = http.path().trim_end_matches('/').to_owned();
            if path.ends_with("/ws") {
                let trimmed_path = path.trim_end_matches("/ws").to_owned();
                http.set_path(if trimmed_path.is_empty() {
                    "/"
                } else {
                    &trimmed_path
                });
            }
            (trim_base(http), url.to_string())
        }
        other => return Err(format!("対応していない Hub URL のスキームです: {other}")),
    };
    Ok(HubEndpoints { http_base, ws_url })
}

fn trim_base(mut url: url::Url) -> String {
    if url.path() == "/" {
        url.set_path("");
    }
    url.to_string().trim_end_matches('/').to_owned()
}

#[cfg(test)]
mod tests {
    use super::*;
    use serde_json::json;

    #[test]
    fn a_settings_file_from_an_older_build_keeps_what_it_has() {
        let older = json!({ "hub_url": "http://hub:8080", "local_node": false });
        let settings: Settings = serde_json::from_value(older).expect("reads");
        assert_eq!(settings.hub_url.as_deref(), Some("http://hub:8080"));
        assert!(!settings.local_node);
        assert!(
            settings.notify,
            "a setting the file lacks takes its default"
        );
        assert!(serde_json::from_value::<Settings>(json!({ "notify": "yes" })).is_err());
    }

    #[test]
    fn voice_defaults_to_local_whisper_and_keeps_cloud_fields_out_of_the_key() {
        let settings = Settings::default();
        assert!(settings.voice_enabled);
        assert_eq!(settings.voice_engine, VoiceEngine::Local);
        assert_eq!(settings.voice_local_model, "whisper-large-v3-turbo");
        assert_eq!(settings.voice_language, None);
        assert_eq!(settings.voice_cloud_url, "https://api.openai.com/v1");
        assert_eq!(settings.voice_cloud_model, "gpt-4o-mini-transcribe");
        let saved = serde_json::to_value(&settings).expect("serializes");
        assert!(saved.get("voice_key").is_none());
        let older =
            serde_json::from_value::<Settings>(json!({ "voice_engine": "cloud" })).expect("reads");
        assert_eq!(older.voice_engine, VoiceEngine::Cloud);
        assert!(older.voice_enabled);
    }

    #[test]
    fn session_monitor_settings_round_trip_without_an_api_key() {
        let defaults = Settings::default();
        assert!(!defaults.session_monitor_enabled);
        assert_eq!(defaults.session_monitor_type, SessionMonitorType::Llm);
        assert!(defaults.session_monitor_llm_base_url.is_empty());
        assert!(defaults.session_monitor_llm_model.is_empty());
        assert!(defaults.session_monitor_decision_base_url.is_empty());
        assert!(defaults.session_monitor_decision_model.is_empty());

        let mut settings = defaults.clone();
        settings.session_monitor_enabled = true;
        settings.session_monitor_type = SessionMonitorType::Decision;
        settings.set_session_monitor_connection(
            SessionMonitorType::Llm,
            "http://localhost:11434/v1".to_owned(),
            "llm-monitor".to_owned(),
        );
        settings.set_session_monitor_connection(
            SessionMonitorType::Decision,
            "https://decision.example.com/v1".to_owned(),
            "decision-monitor".to_owned(),
        );

        let saved = serde_json::to_value(&settings).expect("serializes");
        assert_eq!(saved["session_monitor_enabled"], true);
        assert_eq!(saved["session_monitor_type"], "decision");
        assert_eq!(
            saved["session_monitor_decision_base_url"],
            "https://decision.example.com/v1"
        );
        assert_eq!(saved["session_monitor_decision_model"], "decision-monitor");
        assert!(saved.get("session_monitor_api_key").is_none());
        assert_eq!(
            serde_json::from_value::<Settings>(saved).expect("reads"),
            settings
        );

        let older = serde_json::from_value::<Settings>(json!({
            "session_monitor_enabled": true
        }))
        .expect("reads");
        assert_eq!(older.session_monitor_type, SessionMonitorType::Llm);
        assert!(older.session_monitor_llm_base_url.is_empty());
        assert!(older.session_monitor_decision_base_url.is_empty());
        assert!(
            serde_json::from_value::<Settings>(json!({
                "session_monitor_type": "unknown"
            }))
            .is_err()
        );
    }

    #[test]
    fn session_monitor_validation_requires_http_and_all_fields() {
        use SessionMonitorType::{Decision, Llm};
        assert!(
            validate_session_monitor_connection(Llm, "https://llm.example.com/v1", "m").is_ok()
        );
        assert!(
            validate_session_monitor_connection(Decision, "http://127.0.0.1:8080/v1", "m").is_ok()
        );
        assert!(validate_session_monitor_connection(Llm, "", "m").is_err());
        assert!(validate_session_monitor_connection(Llm, "ftp://llm.example.com", "m").is_err());
        assert!(validate_session_monitor_connection(Llm, "llm.example.com", "m").is_err());
        assert!(validate_session_monitor_connection(Llm, "https://llm.example.com", " ").is_err());
        assert!(validate_session_monitor_api_key(Llm, None).is_err());
        assert!(validate_session_monitor_api_key(Decision, Some("   ")).is_err());
        assert!(validate_session_monitor_api_key(Decision, Some("key")).is_ok());
    }

    #[test]
    fn session_monitor_credentials_are_separate_from_each_other_and_other_keys() {
        use SessionMonitorType::{Decision, Llm};
        assert_ne!(Llm.service(), Decision.service());
        assert_ne!(Llm.account(), Decision.account());
        for kind in [Llm, Decision] {
            assert_ne!(kind.service(), SERVICE);
            assert_ne!(kind.service(), VOICE_SERVICE);
        }
    }

    #[test]
    fn runtime_env_reads_nested_ui_token_and_numeric_port() {
        let runtime = json!({
            "port": 8080,
            "hubUrl": "http://127.0.0.1:8080",
            "tokens": { "ui": "ui-token", "node": "node-token" }
        });
        assert_eq!(runtime_ui_token(&runtime).as_deref(), Some("ui-token"));
        assert_eq!(
            runtime_hub_url(&runtime).as_deref(),
            Some("http://127.0.0.1:8080")
        );
    }

    #[test]
    fn runtime_env_keeps_node_and_ui_tokens_separate() {
        let runtime = json!({
            "tokens": { "ui": "ui-token", "node": "node-token" },
            "nodeId": "gui-test",
            "observerMode": "active",
            "approvalMode": "auto_safe",
            "observerModel": "provider/model"
        });
        assert_eq!(runtime_ui_token(&runtime).as_deref(), Some("ui-token"));
        assert_eq!(runtime_node_token(&runtime).as_deref(), Some("node-token"));
        assert_eq!(
            runtime_string(&runtime, &["nodeId", "node_id"]).as_deref(),
            Some("gui-test")
        );
        assert_eq!(
            runtime_string(&runtime, &["observerMode", "observer_mode"]).as_deref(),
            Some("active")
        );
        assert_eq!(
            runtime_string(&runtime, &["approvalMode", "approval_mode"]).as_deref(),
            Some("auto_safe")
        );
        assert_eq!(
            runtime_string(&runtime, &["observerModel", "observer_model"]).as_deref(),
            Some("provider/model")
        );
    }

    #[test]
    fn runtime_node_token_never_falls_back_to_ui() {
        let runtime = json!({ "tokens": { "ui": "ui-token" } });
        assert_eq!(runtime_node_token(&runtime), None);
    }

    #[test]
    fn numeric_port_is_the_hub_url_fallback() {
        let runtime = json!({ "port": 9123, "tokens": { "ui": "ui-token" } });
        assert_eq!(
            runtime_hub_url(&runtime).as_deref(),
            Some("http://127.0.0.1:9123")
        );
        assert_eq!(runtime_ui_token(&runtime).as_deref(), Some("ui-token"));
    }

    #[test]
    fn explicit_runtime_url_and_token_win() {
        let runtime = json!({
            "port": 9123,
            "hubUrl": "http://hub.example:8080",
            "token": "top-level",
            "tokens": { "ui": "nested" }
        });
        assert_eq!(
            runtime_hub_url(&runtime).as_deref(),
            Some("http://hub.example:8080")
        );
        assert_eq!(runtime_ui_token(&runtime).as_deref(), Some("top-level"));
    }

    #[test]
    fn invalid_port_is_ignored() {
        for port in [0, 70000, -1] {
            let runtime = json!({ "port": port });
            assert_eq!(runtime_hub_url(&runtime), None, "port {port}");
        }
        let runtime = json!({ "port": "8080" });
        assert_eq!(runtime_hub_url(&runtime), None);
    }

    #[test]
    fn derives_ws_from_http_with_a_prefix() {
        let endpoints = endpoints("http://127.0.0.1:8080/pinest").unwrap();
        assert_eq!(endpoints.http_base, "http://127.0.0.1:8080/pinest");
        assert_eq!(endpoints.ws_url, "ws://127.0.0.1:8080/pinest/ws");
    }

    #[test]
    fn derives_http_from_ws() {
        let endpoints = endpoints("wss://hub.example/ws").unwrap();
        assert_eq!(endpoints.http_base, "https://hub.example");
        assert_eq!(endpoints.ws_url, "wss://hub.example/ws");
    }

    #[test]
    fn ws_suffix_is_not_duplicated() {
        let endpoints = endpoints("http://127.0.0.1:8080").unwrap();
        assert_eq!(endpoints.ws_url, "ws://127.0.0.1:8080/ws");
    }
}
