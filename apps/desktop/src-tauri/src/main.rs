#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::collections::HashMap;
use std::path::PathBuf;
use std::process::{Child, Stdio};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};
use std::time::Duration;

use futures_util::{SinkExt, StreamExt};
use base64::Engine;
use serde_json::{json, Value};
use tauri::{Emitter, State};
use tokio::sync::{mpsc, oneshot};
use tokio_tungstenite::tungstenite::client::IntoClientRequest;
use tokio_tungstenite::tungstenite::http::HeaderValue;
use tokio_tungstenite::tungstenite::Message;

type Pending = Arc<Mutex<HashMap<u64, oneshot::Sender<Value>>>>;

struct HubState {
    pending: Pending,
    next_id: AtomicU64,
    outbound: Mutex<Option<mpsc::UnboundedSender<String>>>,
    tasks: Mutex<Vec<tokio::task::JoinHandle<()>>>,
    hub_url: Mutex<String>,
    token: Mutex<String>,
}

struct LocalNodeState {
    child: Mutex<Option<Child>>,
}

impl LocalNodeState {
    fn new() -> Self {
        Self {
            child: Mutex::new(None),
        }
    }
}

impl Drop for LocalNodeState {
    fn drop(&mut self) {
        if let Ok(mut guard) = self.child.lock() {
            if let Some(mut child) = guard.take() {
                kill_tree(&mut child);
            }
        }
    }
}

/// Stops the node and any sidecar it started. A plain kill on Windows leaves
/// the sidecar child running because the node never gets to clean up after
/// TerminateProcess.
fn kill_tree(child: &mut Child) {
    #[cfg(target_os = "windows")]
    {
        let _ = std::process::Command::new("taskkill")
            .args(["/PID", &child.id().to_string(), "/T", "/F"])
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .status();
    }
    let _ = child.kill();
    let _ = child.wait();
}

#[derive(serde::Serialize)]
struct LocalNodeStatus {
    running: bool,
    pid: Option<u32>,
    message: String,
}

fn find_node_binary() -> Result<PathBuf, String> {
    if let Ok(value) = std::env::var("PI_NEST_NODE_BIN") {
        let path = PathBuf::from(value);
        if path.is_file() {
            return Ok(path);
        }
    }
    let exe = std::env::current_exe().map_err(|error| error.to_string())?;
    let name = if cfg!(windows) {
        "pi-nest-node.exe"
    } else {
        "pi-nest-node"
    };
    for ancestor in exe.ancestors() {
        let candidate = ancestor
            .join("packages")
            .join("node-go")
            .join("bin")
            .join(name);
        if candidate.is_file() {
            return Ok(candidate);
        }
    }
    Err("Go ノードのバイナリが見つかりません（pnpm build:node が必要です）".to_owned())
}

fn node_status(state: &LocalNodeState) -> LocalNodeStatus {
    let mut guard = match state.child.lock() {
        Ok(guard) => guard,
        Err(_) => {
            return LocalNodeStatus {
                running: false,
                pid: None,
                message: "状態を読めません".to_owned(),
            }
        }
    };
    if let Some(child) = guard.as_mut() {
        match child.try_wait() {
            Ok(Some(status)) => {
                *guard = None;
                LocalNodeStatus {
                    running: false,
                    pid: None,
                    message: format!("終了しました（{status}）"),
                }
            }
            Ok(None) => LocalNodeStatus {
                running: true,
                pid: Some(child.id()),
                message: "稼働中".to_owned(),
            },
            Err(error) => LocalNodeStatus {
                running: false,
                pid: None,
                message: format!("状態を確認できません: {error}"),
            },
        }
    } else {
        LocalNodeStatus {
            running: false,
            pid: None,
            message: "停止".to_owned(),
        }
    }
}

#[tauri::command]
fn local_node_status(state: State<'_, LocalNodeState>) -> LocalNodeStatus {
    node_status(&state)
}

#[tauri::command]
fn start_local_node(
    hub_state: State<'_, HubState>,
    state: State<'_, LocalNodeState>,
    node_token: String,
    node_id: String,
    state_dir: Option<String>,
    approval_mode: Option<String>,
) -> Result<LocalNodeStatus, String> {
    if node_token.trim().is_empty() {
        return Err("ノードトークンを入力してください".to_owned());
    }
    if node_id.trim().is_empty() {
        return Err("ノード ID を入力してください".to_owned());
    }
    let hub_url = hub_state.hub_url.lock().unwrap().clone();
    if hub_url.is_empty() {
        return Err("先に Hub へ接続してください".to_owned());
    }
    let binary = find_node_binary()?;
    let mut guard = state.child.lock().map_err(|_| "状態を読めません".to_owned())?;
    if let Some(child) = guard.as_mut() {
        if child.try_wait().ok().flatten().is_none() {
            return Err("ローカルノードはすでに稼働しています".to_owned());
        }
        *guard = None;
    }
    let mut command = std::process::Command::new(&binary);
    command
        .env("PI_NEST_HUB_URL", &hub_url)
        .env("PI_NEST_HUB_TOKEN", &node_token)
        .env("PI_NEST_NODE_ID", &node_id)
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::null());
    if let Some(dir) = state_dir.filter(|value| !value.trim().is_empty()) {
        command.env("PI_NEST_NODE_STATE_DIR", dir);
    }
    if let Some(mode) = approval_mode.filter(|value| !value.trim().is_empty()) {
        command.env("PI_NEST_NODE_APPROVAL_MODE", mode);
    }
    let child = command
        .spawn()
        .map_err(|error| format!("ローカルノードを起動できません: {error}"))?;
    *guard = Some(child);
    // node_status locks the same child slot; release it before asking.
    drop(guard);
    Ok(node_status(&state))
}

#[tauri::command]
fn stop_local_node(state: State<'_, LocalNodeState>) -> LocalNodeStatus {
    if let Ok(mut guard) = state.child.lock() {
        if let Some(mut child) = guard.take() {
            kill_tree(&mut child);
        }
    }
    node_status(&state)
}

impl HubState {
    fn new() -> Self {
        Self {
            pending: Arc::new(Mutex::new(HashMap::new())),
            next_id: AtomicU64::new(1),
            outbound: Mutex::new(None),
            tasks: Mutex::new(Vec::new()),
            hub_url: Mutex::new(String::new()),
            token: Mutex::new(String::new()),
        }
    }
}

fn websocket_url(hub_url: &str) -> Result<String, String> {
    let mut parsed = url::Url::parse(hub_url).map_err(|error| error.to_string())?;
    match parsed.scheme() {
        "http" => {
            parsed.set_scheme("ws").map_err(|_| "invalid URL".to_owned())?;
        }
        "https" => {
            parsed.set_scheme("wss").map_err(|_| "invalid URL".to_owned())?;
        }
        other => return Err(format!("unsupported URL scheme {other}")),
    }
    let path = format!("{}/ws", parsed.path().trim_end_matches('/'));
    parsed.set_path(&path);
    parsed.set_query(None);
    Ok(parsed.to_string())
}

/// Opens the Hub WebSocket. Responses go to the waiting `rpc` call; every
/// other message is forwarded to the Solid frontend as `hub-event`.
#[tauri::command]
async fn connect(
    app: tauri::AppHandle,
    state: State<'_, HubState>,
    hub_url: String,
    token: String,
) -> Result<(), String> {
    let ws_url = websocket_url(&hub_url)?;
    let mut request = ws_url
        .as_str()
        .into_client_request()
        .map_err(|error| error.to_string())?;
    let header = HeaderValue::from_str(&format!("Bearer {token}"))
        .map_err(|error| error.to_string())?;
    request.headers_mut().insert("Authorization", header);

    let (stream, _) = tokio_tungstenite::connect_async(request)
        .await
        .map_err(|error| format!("WebSocket connect failed: {error}"))?;
    let (mut write, mut read) = stream.split();
    let (outbound_tx, mut outbound_rx) = mpsc::unbounded_channel::<String>();

    if let Ok(mut tasks) = state.tasks.lock() {
        for task in tasks.drain(..) {
            task.abort();
        }
    }
    *state.outbound.lock().unwrap() = Some(outbound_tx);
    *state.hub_url.lock().unwrap() = hub_url;
    *state.token.lock().unwrap() = token;

    let writer = tokio::spawn(async move {
        while let Some(text) = outbound_rx.recv().await {
            if write.send(Message::Text(text.into())).await.is_err() {
                break;
            }
        }
    });

    let pending = Arc::clone(&state.pending);
    let reader_app = app.clone();
    let reader = tokio::spawn(async move {
        while let Some(message) = read.next().await {
            match message {
                Ok(Message::Text(text)) => {
                    let Ok(value) = serde_json::from_str::<Value>(&text) else {
                        continue;
                    };
                    if let Some(id) = value.get("id").and_then(Value::as_u64) {
                        let sender = pending.lock().unwrap().remove(&id);
                        if let Some(sender) = sender {
                            let _ = sender.send(value);
                        }
                    } else if value.get("method").is_some() {
                        let _ = reader_app.emit("hub-event", value);
                    }
                }
                Ok(Message::Close(_)) => break,
                Err(_) => break,
                _ => {}
            }
        }
        let _ = reader_app.emit("hub-closed", ());
    });

    state.tasks.lock().unwrap().extend([writer, reader]);
    Ok(())
}

#[tauri::command]
async fn rpc(
    state: State<'_, HubState>,
    method: String,
    params: Option<Value>,
) -> Result<Value, String> {
    let method_name = method.clone();
    let id = state.next_id.fetch_add(1, Ordering::SeqCst);
    let (sender, receiver) = oneshot::channel();
    state.pending.lock().unwrap().insert(id, sender);
    let message = json!({
        "jsonrpc": "2.0",
        "id": id,
        "method": method,
        "params": params.unwrap_or_else(|| json!({})),
    });
    let outbound = state
        .outbound
        .lock()
        .unwrap()
        .clone()
        .ok_or_else(|| "Hub に接続されていません".to_owned())?;
    if outbound.send(message.to_string()).is_err() {
        state.pending.lock().unwrap().remove(&id);
        return Err("Hub との接続が切れました".to_owned());
    }
    match tokio::time::timeout(Duration::from_secs(120), receiver).await {
        Ok(Ok(value)) => match value.get("error") {
            Some(error) => Err(error
                .get("message")
                .and_then(Value::as_str)
                .unwrap_or("Hub request failed")
                .to_owned()),
            None => Ok(value.get("result").cloned().unwrap_or(Value::Null)),
        },
        _ => {
            state.pending.lock().unwrap().remove(&id);
            Err(format!("{method_name} がタイムアウトしました"))
        }
    }
}

#[tauri::command]
async fn http_get(state: State<'_, HubState>, path: String) -> Result<Value, String> {
    let base = state.hub_url.lock().unwrap().clone();
    let token = state.token.lock().unwrap().clone();
    let url = format!("{}{}", base.trim_end_matches('/'), path);
    tauri::async_runtime::spawn_blocking(move || {
        let mut response = ureq::get(&url)
            .header("Authorization", &format!("Bearer {token}"))
            .header("Accept", "application/json")
            .call()
            .map_err(|error| error.to_string())?;
        let status = response.status().as_u16();
        let body = response
            .body_mut()
            .read_to_string()
            .map_err(|error| error.to_string())?;
        if !(200..300).contains(&status) {
            return Err(format!(
                "HTTP {status}: {}",
                body.chars().take(300).collect::<String>()
            ));
        }
        serde_json::from_str::<Value>(&body).map_err(|error| error.to_string())
    })
    .await
    .map_err(|error| error.to_string())?
}

/// Authenticated JSON write for the Hub's management endpoints (definitions).
#[tauri::command]
async fn http_json(
    state: State<'_, HubState>,
    method: String,
    path: String,
    body: Option<Value>,
) -> Result<Value, String> {
    let base = state.hub_url.lock().unwrap().clone();
    let token = state.token.lock().unwrap().clone();
    let url = format!("{}{}", base.trim_end_matches('/'), path);
    tauri::async_runtime::spawn_blocking(move || {
        let authorization = format!("Bearer {token}");
        let mut response = match method.as_str() {
            "PUT" => ureq::put(&url)
                .header("Authorization", &authorization)
                .header("Accept", "application/json")
                .header("Content-Type", "application/json")
                .send(body.unwrap_or_else(|| json!({})).to_string())
                .map_err(|error| error.to_string())?,
            "DELETE" => ureq::delete(&url)
                .header("Authorization", &authorization)
                .header("Accept", "application/json")
                .call()
                .map_err(|error| error.to_string())?,
            other => return Err(format!("unsupported HTTP method {other}")),
        };
        let status = response.status().as_u16();
        let text = response
            .body_mut()
            .read_to_string()
            .map_err(|error| error.to_string())?;
        if !(200..300).contains(&status) {
            return Err(format!(
                "HTTP {status}: {}",
                text.chars().take(300).collect::<String>()
            ));
        }
        if text.is_empty() {
            return Ok(Value::Null);
        }
        serde_json::from_str::<Value>(&text).map_err(|error| error.to_string())
    })
    .await
    .map_err(|error| error.to_string())?
}

/// Opens an authorization URL in the system browser. The URL only carries the
/// OAuth start parameters; the management key stays in the node.
#[tauri::command]
fn open_url(url: String) -> Result<(), String> {
    #[cfg(target_os = "windows")]
    let spawned = std::process::Command::new("cmd")
        .args(["/c", "start", "", &url])
        .spawn();
    #[cfg(target_os = "macos")]
    let spawned = std::process::Command::new("open").arg(&url).spawn();
    #[cfg(all(unix, not(target_os = "macos")))]
    let spawned = std::process::Command::new("xdg-open").arg(&url).spawn();
    spawned.map(|_| ()).map_err(|error| error.to_string())
}

/// Development launchers pass the throwaway Hub URL and tokens on the command
/// line so a dev run never needs the real settings file.
#[tauri::command]
fn startup_args() -> Value {
    let mut hub_url = String::new();
    let mut token = String::new();
    let mut node_id = String::new();
    let mut args = std::env::args().skip(1);
    while let Some(arg) = args.next() {
        match arg.as_str() {
            "--hub-url" => hub_url = args.next().unwrap_or_default(),
            "--token" => token = args.next().unwrap_or_default(),
            "--node-id" => node_id = args.next().unwrap_or_default(),
            _ => {}
        }
    }
    json!({ "hubUrl": hub_url, "token": token, "nodeId": node_id })
}

#[derive(serde::Serialize)]
struct FolderFile {
    path: String,
    content_base64: String,
}

/// Reads a folder the user picked for a Hub-managed skill. The Hub stores the
/// bytes; nodes never need a local path. Limits keep an accidental huge pick
/// from exhausting memory.
#[tauri::command]
fn read_folder(path: String) -> Result<Vec<FolderFile>, String> {
    let root = std::path::PathBuf::from(&path);
    let mut files: Vec<FolderFile> = Vec::new();
    let mut stack = vec![root.clone()];
    let mut total: u64 = 0;
    while let Some(dir) = stack.pop() {
        let entries = std::fs::read_dir(&dir).map_err(|error| error.to_string())?;
        for entry in entries {
            let entry = entry.map_err(|error| error.to_string())?;
            let kind = entry.file_type().map_err(|error| error.to_string())?;
            let entry_path = entry.path();
            if kind.is_dir() {
                stack.push(entry_path);
                continue;
            }
            if !kind.is_file() {
                continue;
            }
            let metadata = entry.metadata().map_err(|error| error.to_string())?;
            if metadata.len() > 4 * 1024 * 1024 {
                return Err(format!("ファイルが大きすぎます: {}", entry_path.display()));
            }
            total += metadata.len();
            if total > 16 * 1024 * 1024 {
                return Err("フォルダが大きすぎます（16MB まで）".to_owned());
            }
            if files.len() >= 200 {
                return Err("ファイル数が多すぎます（200 まで）".to_owned());
            }
            let bytes = std::fs::read(&entry_path).map_err(|error| error.to_string())?;
            let relative = entry_path
                .strip_prefix(&root)
                .map_err(|error| error.to_string())?;
            files.push(FolderFile {
                path: relative.to_string_lossy().replace('\\', "/"),
                content_base64: base64::engine::general_purpose::STANDARD.encode(bytes),
            });
        }
    }
    Ok(files)
}

fn main() {
    tauri::Builder::default()
        .plugin(tauri_plugin_dialog::init())
        .manage(HubState::new())
        .manage(LocalNodeState::new())
        .invoke_handler(tauri::generate_handler![
            connect,
            rpc,
            http_get,
            http_json,
            open_url,
            read_folder,
            startup_args,
            local_node_status,
            start_local_node,
            stop_local_node
        ])
        .run(tauri::generate_context!())
        .expect("error while running PiNest desktop");
}
