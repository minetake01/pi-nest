//! The program that holds this GUI's key and speaks with the Hub. It is written
//! in Go, like the Hub and the node, so that signing and checking exist once.
//! It ends with its input, and so with this app however the app ends.

use std::collections::HashMap;
use std::path::PathBuf;
use std::process::Stdio;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Arc, Mutex};

use serde_json::{json, Value};
use tauri::{AppHandle, Emitter, Manager};
use tokio::io::{AsyncBufReadExt, AsyncWriteExt, BufReader};
use tokio::sync::{mpsc, oneshot};

use crate::program;

type Answer = Result<Value, String>;
type Pending = Arc<Mutex<HashMap<u64, oneshot::Sender<Answer>>>>;

#[derive(Default)]
pub struct Link {
    running: tokio::sync::Mutex<Option<Running>>,
    next_id: AtomicU64,
}

#[derive(Clone)]
struct Running {
    outbound: mpsc::UnboundedSender<String>,
    pending: Pending,
}

const LOST: &str = "Hub との接続を担うプログラムが終了しました。もう一度接続してください";

impl Link {
    pub async fn call(&self, app: &AppHandle, method: &str, params: Value) -> Answer {
        let running = {
            let mut running = self.running.lock().await;
            match running.as_ref() {
                Some(process) if !process.outbound.is_closed() => process.clone(),
                _ => running.insert(start(app)?).clone(),
            }
        };
        let id = self.next_id.fetch_add(1, Ordering::SeqCst);
        let (sender, receiver) = oneshot::channel();
        running.pending.lock().unwrap().insert(id, sender);
        let request = json!({ "id": id, "method": method, "params": params });
        if running.outbound.send(format!("{request}\n")).is_err() {
            running.pending.lock().unwrap().remove(&id);
            return Err(LOST.to_owned());
        }
        receiver.await.unwrap_or_else(|_| Err(LOST.to_owned()))
    }
}

fn folder(app: &AppHandle) -> Result<PathBuf, String> {
    if let Some(folder) = std::env::var_os("POD_HARNESS_GUI_STATE_DIR").filter(|value| !value.is_empty()) {
        return Ok(folder.into());
    }
    let data = app.path().app_local_data_dir().map_err(|error| error.to_string())?;
    Ok(data.join("device"))
}

fn start(app: &AppHandle) -> Result<Running, String> {
    let (log, _) = program::create_log(app, "gui-link.log")?;
    let mut child = program::command()?
        .arg("gui-link")
        .arg(folder(app)?)
        .stdin(Stdio::piped())
        .stdout(Stdio::piped())
        .stderr(log)
        .spawn()
        .map_err(program::cannot_start)?;
    let mut input = child.stdin.take().expect("stdin is piped");
    let mut lines = BufReader::new(child.stdout.take().expect("stdout is piped")).lines();
    let (outbound, mut requests) = mpsc::unbounded_channel::<String>();
    let pending = Pending::default();

    let writer = tauri::async_runtime::spawn(async move {
        while let Some(request) = requests.recv().await {
            if input.write_all(request.as_bytes()).await.is_err() {
                break;
            }
        }
    });
    let answers = Arc::clone(&pending);
    let app = app.clone();
    tauri::async_runtime::spawn(async move {
        while let Ok(Some(line)) = lines.next_line().await {
            let Ok(mut message) = serde_json::from_str::<Value>(&line) else {
                continue;
            };
            if let Some(event) = message["event"].as_str() {
                let _ = app.emit(event, &message["payload"]);
                continue;
            }
            let sender = message["id"].as_u64().and_then(|id| answers.lock().unwrap().remove(&id));
            if let Some(sender) = sender {
                let _ = sender.send(match message["error"].as_str() {
                    Some(error) => Err(error.to_owned()),
                    None => Ok(message["result"].take()),
                });
            }
        }
        writer.abort();
        answers.lock().unwrap().clear();
        let _ = child.kill().await;
        let _ = app.emit("hub-closed", ());
    });
    Ok(Running { outbound, pending })
}
