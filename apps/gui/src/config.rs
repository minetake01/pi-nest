//! Startup sources and Hub endpoint normalization.
//!
//! Precedence: CLI > environment > `~/.pi-nest/runtime-env.json` > saved
//! settings. The token is never written to the JSON config; it goes to the OS
//! credential store through `rune::Credentials`.

use std::env;
use std::fs;
use std::path::{Path, PathBuf};

use serde_json::Value;

const SERVICE: &str = "dev.pinest.gui";
const TOKEN_ACCOUNT: &str = "hub-token";
const DEFAULT_HUB_URL: &str = "http://127.0.0.1:8080";

#[derive(Clone, Default)]
pub struct StartupConfig {
    pub hub_url: Option<String>,
    pub ws_url: Option<String>,
    pub token: Option<String>,
    pub node_token: Option<String>,
    pub node_id: Option<String>,
    pub node_state_dir: Option<String>,
    pub observer_mode: Option<String>,
    pub observer_model: Option<String>,
    pub repo_root: Option<String>,
    pub node_bin: Option<String>,
    pub session_id: Option<String>,
    pub show_silent: bool,
    pub no_connect: bool,
    pub token_store_warning: Option<String>,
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
    let saved_url = read_saved_config();

    let hub_url = cli
        .hub_url
        .clone()
        .or_else(|| env_string("PI_NEST_HUB_URL"))
        .or_else(|| runtime_hub_url(&runtime))
        .or(saved_url);
    let ws_url = cli
        .ws_url
        .clone()
        .or_else(|| env_string("PI_NEST_HUB_WS_URL"))
        .or_else(|| runtime_string(&runtime, &["ws_url", "wsUrl", "PI_NEST_HUB_WS_URL"]));
    let env_token = env_string("PI_NEST_UI_TOKEN");
    let runtime_token = runtime_ui_token(&runtime);
    let (stored_token, token_store_warning) = read_stored_token();
    let token = cli
        .token
        .clone()
        .or(env_token)
        .or(runtime_token)
        .or(stored_token);

    // A WS-only source still tells us where the Hub is; derive the HTTP base
    // from it instead of silently pairing it with the loopback default.
    let hub_url = match (hub_url, ws_url.as_ref()) {
        (Some(url), _) => Some(url),
        (None, Some(ws)) => Some(ws.clone()),
        (None, None) => None,
    };

    StartupConfig {
        hub_url: hub_url.or_else(|| Some(DEFAULT_HUB_URL.to_owned())),
        ws_url,
        token,
        node_token: cli
            .node_token
            .clone()
            .or_else(|| env_string("PI_NEST_NODE_TOKEN"))
            .or_else(|| env_string("PI_NEST_HUB_TOKEN"))
            .or_else(|| runtime_node_token(&runtime)),
        node_id: cli
            .node_id
            .clone()
            .or_else(|| env_string("PI_NEST_NODE_ID"))
            .or_else(|| runtime_string(&runtime, &["nodeId", "node_id"])),
        node_state_dir: env_string("PI_NEST_NODE_STATE_DIR")
            .or_else(|| runtime_string(&runtime, &["nodeStateDir", "node_state_dir"])),
        observer_mode: runtime_string(&runtime, &["observerMode", "observer_mode"]),
        observer_model: runtime_string(&runtime, &["observerModel", "observer_model"]),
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
        session_id: cli
            .session_id
            .clone()
            .or_else(|| runtime_string(&runtime, &["session_id", "sessionId"]))
            .or_else(read_saved_session),
        show_silent: cli.show_silent
            || env_flag("PI_NEST_SHOW_SILENT")
            || runtime_bool(&runtime, &["show_silent", "showSilent"]),
        no_connect: cli.no_connect || env_flag("PI_NEST_NO_CONNECT"),
        token_store_warning,
    }
}

#[derive(Default)]
struct CliArgs {
    hub_url: Option<String>,
    ws_url: Option<String>,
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
            "--ws-url" => args.ws_url = next().map(str::to_owned),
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

fn runtime_env_path() -> Option<PathBuf> {
    home_dir().map(|home| home.join(".pi-nest").join("runtime-env.json"))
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
    runtime_string(
        value,
        &[
            "nodeToken",
            "node_token",
            "PI_NEST_NODE_TOKEN",
            "PI_NEST_HUB_TOKEN",
        ],
    )
    .or_else(|| {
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

fn read_saved_config() -> Option<String> {
    let value = read_json(&saved_config_path()?)?;
    value
        .get("hub_url")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(str::to_owned)
}

fn read_saved_session() -> Option<String> {
    let value = read_json(&saved_config_path()?)?;
    value
        .get("session_id")
        .and_then(Value::as_str)
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(str::to_owned)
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
        Err(error) => (
            None,
            Some(format!("Credential store is unavailable: {error}")),
        ),
    }
}

pub fn store_token(token: &str) -> Result<(), String> {
    let credentials = rune::credentials::Credentials::system();
    credentials
        .write(SERVICE, TOKEN_ACCOUNT, token.as_bytes())
        .map_err(|error| format!("Could not save the token: {error}"))
}

pub fn forget_token() -> Result<(), String> {
    let credentials = rune::credentials::Credentials::system();
    credentials
        .delete(SERVICE)
        .map_err(|error| format!("Could not delete the token: {error}"))
}

pub fn save_settings(hub_url: &str, session_id: Option<&str>) {
    let Some(path) = saved_config_path() else {
        return;
    };
    if let Some(parent) = path.parent() {
        let _ = fs::create_dir_all(parent);
    }
    let body = serde_json::json!({
        "hub_url": hub_url,
        "session_id": session_id,
    });
    if let Ok(text) = serde_json::to_string_pretty(&body) {
        let _ = fs::write(path, text);
    }
}

pub fn endpoints(hub_url: &str, ws_override: Option<&str>) -> Result<HubEndpoints, String> {
    let trimmed = hub_url.trim().trim_end_matches('/');
    if trimmed.is_empty() {
        return Err("Hub URL is empty".to_owned());
    }
    let with_scheme = if trimmed.contains("://") {
        trimmed.to_owned()
    } else {
        format!("http://{trimmed}")
    };
    let url = url::Url::parse(&with_scheme).map_err(|error| format!("Invalid Hub URL: {error}"))?;
    let scheme = url.scheme();
    let (http_base, ws_default) = match scheme {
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
                .map_err(|_| "Could not derive the WebSocket URL".to_owned())?;
            let base_path = ws.path().trim_end_matches('/').to_owned();
            ws.set_path(&format!("{base_path}/ws"));
            (trim_base(base), ws.to_string())
        }
        "ws" | "wss" => {
            let mut http = url.clone();
            http.set_scheme(if scheme == "wss" { "https" } else { "http" })
                .map_err(|_| "Could not derive the HTTP URL".to_owned())?;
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
        other => return Err(format!("Unsupported Hub URL scheme: {other}")),
    };
    let ws_url = ws_override
        .map(str::trim)
        .filter(|value| !value.is_empty())
        .map(str::to_owned)
        .unwrap_or(ws_default);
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
        let endpoints = endpoints("http://127.0.0.1:8080/pinest", None).unwrap();
        assert_eq!(endpoints.http_base, "http://127.0.0.1:8080/pinest");
        assert_eq!(endpoints.ws_url, "ws://127.0.0.1:8080/pinest/ws");
    }

    #[test]
    fn derives_http_from_ws() {
        let endpoints = endpoints("wss://hub.example/ws", None).unwrap();
        assert_eq!(endpoints.http_base, "https://hub.example");
        assert_eq!(endpoints.ws_url, "wss://hub.example/ws");
    }

    #[test]
    fn override_wins() {
        let endpoints = endpoints("http://127.0.0.1:8080", Some("ws://127.0.0.1:9999/ws")).unwrap();
        assert_eq!(endpoints.ws_url, "ws://127.0.0.1:9999/ws");
    }
}
