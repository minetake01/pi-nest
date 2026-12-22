#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

use std::collections::{HashMap, VecDeque};
use std::io::{BufRead, BufReader, Read};
use std::path::PathBuf;
use std::process::{Child, Stdio};
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};

use futures_util::{SinkExt, StreamExt};
use base64::Engine;
use serde_json::{json, Value};
use tauri::{Emitter, Manager, State};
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

/// The programs this app can run on this PC.
#[derive(Clone, Copy, PartialEq, Eq, Hash, serde::Deserialize)]
#[serde(rename_all = "snake_case")]
enum LocalProgram {
    Node,
    MemoryRunner,
}

impl LocalProgram {
    fn binary_name(self) -> &'static str {
        match (self, cfg!(windows)) {
            (Self::Node, true) => "pi-nest-node.exe",
            (Self::Node, false) => "pi-nest-node",
            (Self::MemoryRunner, true) => "pi-nest-memory.exe",
            (Self::MemoryRunner, false) => "pi-nest-memory",
        }
    }

    fn binary_env(self) -> &'static str {
        match self {
            Self::Node => "PI_NEST_NODE_BIN",
            Self::MemoryRunner => "PI_NEST_MEMORY_BIN",
        }
    }
}

const LOG_LINES: usize = 300;

type ProcessLog = Arc<Mutex<VecDeque<String>>>;

#[derive(Default)]
struct LocalProcess {
    child: Option<Child>,
    exit: Option<String>,
    log: ProcessLog,
}

#[derive(Default)]
struct LocalProcesses(Mutex<HashMap<LocalProgram, LocalProcess>>);

impl Drop for LocalProcesses {
    fn drop(&mut self) {
        if let Ok(processes) = self.0.get_mut() {
            for process in processes.values_mut() {
                if let Some(mut child) = process.child.take() {
                    kill_tree(&mut child);
                }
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
struct LocalProcessStatus {
    running: bool,
    pid: Option<u32>,
    message: String,
    log: Vec<String>,
}

fn find_binary(program: LocalProgram) -> Result<PathBuf, String> {
    if let Ok(value) = std::env::var(program.binary_env()) {
        let path = PathBuf::from(&value);
        if !path.is_file() {
            return Err(format!("{} のファイルがありません: {value}", program.binary_env()));
        }
        return Ok(path);
    }
    let exe = std::env::current_exe().map_err(|error| error.to_string())?;
    exe.ancestors()
        .map(|ancestor| {
            ancestor
                .join("packages")
                .join("node")
                .join("bin")
                .join(program.binary_name())
        })
        .find(|candidate| candidate.is_file())
        .ok_or_else(|| {
            format!(
                "{} が見つかりません（pnpm build:node が必要です）",
                program.binary_name()
            )
        })
}

impl LocalProcess {
    fn status(&mut self) -> Result<LocalProcessStatus, String> {
        if let Some(child) = self.child.as_mut() {
            if let Some(status) = child.try_wait().map_err(|error| error.to_string())? {
                self.child = None;
                self.exit = Some(format!("終了しました（{status}）"));
            }
        }
        let pid = self.child.as_ref().map(Child::id);
        Ok(LocalProcessStatus {
            running: pid.is_some(),
            pid,
            message: match (&pid, &self.exit) {
                (Some(_), _) => "稼働中".to_owned(),
                (None, Some(exit)) => exit.clone(),
                (None, None) => "停止".to_owned(),
            },
            log: self.log.lock().unwrap().iter().cloned().collect(),
        })
    }
}

fn collect_log(stream: impl Read + Send + 'static, log: ProcessLog) {
    std::thread::spawn(move || {
        for line in BufReader::new(stream).lines().map_while(Result::ok) {
            let mut log = log.lock().unwrap();
            if log.len() == LOG_LINES {
                log.pop_front();
            }
            log.push_back(line);
        }
    });
}

fn start_program(
    processes: &LocalProcesses,
    program: LocalProgram,
    env: &[(&str, String)],
) -> Result<LocalProcessStatus, String> {
    let binary = find_binary(program)?;
    let mut processes = processes.0.lock().unwrap();
    let process = processes.entry(program).or_default();
    if process.status()?.running {
        return Err("すでに稼働しています".to_owned());
    }
    let mut command = std::process::Command::new(&binary);
    command
        .envs(env.iter().map(|(key, value)| (key, value)))
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped());
    #[cfg(target_os = "windows")]
    {
        use std::os::windows::process::CommandExt;
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        command.creation_flags(CREATE_NO_WINDOW);
    }
    let mut child = command
        .spawn()
        .map_err(|error| format!("{} を起動できません: {error}", program.binary_name()))?;
    let log = ProcessLog::default();
    if let Some(stdout) = child.stdout.take() {
        collect_log(stdout, Arc::clone(&log));
    }
    if let Some(stderr) = child.stderr.take() {
        collect_log(stderr, Arc::clone(&log));
    }
    *process = LocalProcess {
        child: Some(child),
        exit: None,
        log,
    };
    process.status()
}

#[tauri::command]
fn local_process_status(
    processes: State<'_, LocalProcesses>,
    program: LocalProgram,
) -> Result<LocalProcessStatus, String> {
    processes.0.lock().unwrap().entry(program).or_default().status()
}

#[tauri::command]
fn stop_local_process(
    processes: State<'_, LocalProcesses>,
    program: LocalProgram,
) -> Result<LocalProcessStatus, String> {
    let mut processes = processes.0.lock().unwrap();
    let process = processes.entry(program).or_default();
    if let Some(mut child) = process.child.take() {
        kill_tree(&mut child);
        process.exit = None;
    }
    process.status()
}

#[tauri::command]
fn start_local_node(
    hub: State<'_, HubState>,
    processes: State<'_, LocalProcesses>,
    node_token: String,
    node_id: String,
    state_dir: String,
) -> Result<LocalProcessStatus, String> {
    if node_token.trim().is_empty() {
        return Err("ノードトークンを入力してください".to_owned());
    }
    if node_id.trim().is_empty() {
        return Err("ノード ID を入力してください".to_owned());
    }
    let mut env = vec![
        ("PI_NEST_HUB_URL", hub.connected_url()?),
        ("PI_NEST_HUB_TOKEN", node_token),
        ("PI_NEST_NODE_ID", node_id),
    ];
    if !state_dir.trim().is_empty() {
        env.push(("PI_NEST_NODE_STATE_DIR", state_dir));
    }
    start_program(&processes, LocalProgram::Node, &env)
}

/// The runner reads the local node's model settings, so an API key is stored
/// once for this PC.
#[tauri::command]
#[allow(clippy::too_many_arguments)]
fn start_memory_runner(
    app: tauri::AppHandle,
    hub: State<'_, HubState>,
    processes: State<'_, LocalProcesses>,
    token: String,
    model: String,
    interval_ms: u64,
    only_when_idle: bool,
    node_state_dir: String,
) -> Result<LocalProcessStatus, String> {
    if token.trim().is_empty() {
        return Err("Memory Runner のトークンを入力してください".to_owned());
    }
    if model.is_empty() {
        return Err("モデルを選んでください".to_owned());
    }
    if interval_ms < 1000 {
        return Err("実行間隔は 1 秒以上にしてください".to_owned());
    }
    let state_dir = if node_state_dir.trim().is_empty() {
        let home = app.path().home_dir().map_err(|error| error.to_string())?;
        home.join(".pi-nest").join("node")
    } else {
        PathBuf::from(node_state_dir)
    };
    let mut env = vec![
        ("PI_NEST_HUB_URL", hub.connected_url()?),
        ("PI_NEST_MEMORY_TOKEN", token),
        ("PI_NEST_MEMORY_MODEL", model),
        ("PI_NEST_MEMORY_INTERVAL_MS", interval_ms.to_string()),
        ("PI_NEST_MEMORY_ONLY_WHEN_IDLE", only_when_idle.to_string()),
    ];
    if std::env::var_os("PI_NEST_MODEL_SETTINGS").is_none() {
        env.push((
            "PI_NEST_MODEL_SETTINGS",
            state_dir.join("models.json").to_string_lossy().into_owned(),
        ));
    }
    start_program(&processes, LocalProgram::MemoryRunner, &env)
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

    fn connected_url(&self) -> Result<String, String> {
        let url = self.hub_url.lock().unwrap().clone();
        if url.is_empty() {
            return Err("先に Hub へ接続してください".to_owned());
        }
        Ok(url)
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
    // Dropping a sender fails the call that was waiting on the old connection.
    state.pending.lock().unwrap().clear();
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
        pending.lock().unwrap().clear();
        let _ = reader_app.emit("hub-closed", ());
    });

    state.tasks.lock().unwrap().extend([writer, reader]);
    Ok(())
}

/// Waits as long as the Hub does: it times out node calls itself, and a prompt
/// answers only when its turn ends.
#[tauri::command]
async fn rpc(
    state: State<'_, HubState>,
    method: String,
    params: Option<Value>,
) -> Result<Value, String> {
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
    match receiver.await {
        Ok(value) => match value.get("error") {
            Some(error) => Err(error
                .get("message")
                .and_then(Value::as_str)
                .unwrap_or("Hub request failed")
                .to_owned()),
            None => Ok(value.get("result").cloned().unwrap_or(Value::Null)),
        },
        Err(_) => Err("Hub との接続が切れました".to_owned()),
    }
}

#[tauri::command]
async fn http_get(state: State<'_, HubState>, path: String) -> Result<Value, String> {
    hub_http(&state, "GET", path, None).await
}

/// Authenticated JSON write for the Hub's management endpoints (definitions).
#[tauri::command]
async fn http_json(
    state: State<'_, HubState>,
    method: String,
    path: String,
    body: Option<Value>,
) -> Result<Value, String> {
    hub_http(&state, &method, path, body).await
}

/// A context snapshot can be as large as the Hub's own 64MB blob limit.
const MAX_RESPONSE_BYTES: u64 = 64 * 1024 * 1024;

async fn hub_http(
    state: &HubState,
    method: &str,
    path: String,
    body: Option<Value>,
) -> Result<Value, String> {
    let base = state.connected_url()?;
    let token = state.token.lock().unwrap().clone();
    let request = tauri::http::Request::builder()
        .method(method)
        .uri(format!("{}{}", base.trim_end_matches('/'), path))
        .header("Authorization", format!("Bearer {token}"))
        .header("Accept", "application/json")
        .header("Content-Type", "application/json")
        .body(body.map(|value| value.to_string()).unwrap_or_default())
        .map_err(|error| error.to_string())?;
    tauri::async_runtime::spawn_blocking(move || {
        let agent: ureq::Agent = ureq::Agent::config_builder()
            .http_status_as_error(false)
            .build()
            .into();
        let mut response = if request.body().is_empty() {
            agent.run(request.map(|_| ()))
        } else {
            agent.run(request)
        }
        .map_err(|error| error.to_string())?;
        let status = response.status().as_u16();
        let text = response
            .body_mut()
            .with_config()
            .limit(MAX_RESPONSE_BYTES)
            .read_to_string()
            .map_err(|error| error.to_string())?;
        let value = serde_json::from_str::<Value>(&text).map_err(|error| error.to_string());
        if !(200..300).contains(&status) {
            let message = value
                .ok()
                .and_then(|value| value["error"]["message"].as_str().map(str::to_owned))
                .unwrap_or_else(|| text.chars().take(300).collect());
            return Err(format!("HTTP {status}: {message}"));
        }
        value
    })
    .await
    .map_err(|error| error.to_string())?
}

/// Opens an authorization URL in the system browser. The URL only carries the
/// OAuth start parameters; the management key stays in the node.
#[tauri::command]
fn open_url(url: String) -> Result<(), String> {
    let scheme = url::Url::parse(&url)
        .map_err(|error| error.to_string())?
        .scheme()
        .to_owned();
    if scheme != "https" && scheme != "http" {
        return Err(format!("ブラウザで開けない URL です: {scheme}"));
    }
    // Not `cmd /c start`: cmd would cut the URL at its first `&`.
    #[cfg(target_os = "windows")]
    let spawned = std::process::Command::new("rundll32")
        .args(["url.dll,FileProtocolHandler", &url])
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
            // The Hub accepts 10MB of JSON, and base64 adds a third.
            if total > 7 * 1024 * 1024 {
                return Err("フォルダが大きすぎます（7MB まで）".to_owned());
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
        .manage(LocalProcesses::default())
        .invoke_handler(tauri::generate_handler![
            connect,
            rpc,
            http_get,
            http_json,
            open_url,
            read_folder,
            startup_args,
            local_process_status,
            stop_local_process,
            start_local_node,
            start_memory_runner
        ])
        .run(tauri::generate_context!())
        .expect("error while running PiNest desktop");
}
