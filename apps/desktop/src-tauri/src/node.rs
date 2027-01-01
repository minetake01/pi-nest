//! The node this app runs on this PC. It follows the Hub connection and nobody
//! has to start it: connecting starts it, and only quitting the app or moving to
//! another Hub ends it.

use std::path::Path;
use std::process::Stdio;

use serde_json::json;
use tauri::{AppHandle, Emitter};
use tokio::process::Child;
use tokio::sync::{oneshot, Mutex};

use crate::link::Link;
use crate::program;

pub struct LocalNode {
    /// None when the app was started without a node.
    name: Option<String>,
    state: Mutex<NodeState>,
}

#[derive(Default)]
struct NodeState {
    /// The Hub the window is connected to.
    hub: String,
    running: Option<Running>,
}

struct Running {
    hub: String,
    stop: oneshot::Sender<()>,
    watcher: tauri::async_runtime::JoinHandle<()>,
}

impl LocalNode {
    pub fn new(enabled: bool) -> Self {
        let name = enabled.then(|| {
            std::env::var("POD_HARNESS_NODE_ID")
                .ok()
                .map(|name| name.trim().to_owned())
                .filter(|name| !name.is_empty())
                .unwrap_or_else(|| gethostname::gethostname().to_string_lossy().into_owned())
        });
        Self { name, state: Mutex::default() }
    }

    /// The name this PC registers with. A node that is registered keeps the name
    /// it has, which `local-node` then announces.
    pub fn name(&self) -> Option<&str> {
        self.name.as_deref()
    }

    /// Leaves a node that already serves this Hub alone, so that the work it is
    /// doing outlives a lost connection of the window.
    pub async fn serve(&self, app: &AppHandle, link: &Link, hub: String) {
        let mut state = self.state.lock().await;
        state.hub = hub;
        self.ensure(app, link, &mut state, false).await;
    }

    pub async fn restart(&self, app: &AppHandle, link: &Link) {
        let mut state = self.state.lock().await;
        self.ensure(app, link, &mut state, true).await;
    }

    /// A node that cannot run is reported as `node-stopped`: the window still
    /// works with the other nodes. `renew` lets a revoked node come back as a new
    /// one, which only a person may decide.
    async fn ensure(&self, app: &AppHandle, link: &Link, state: &mut NodeState, renew: bool) {
        if self.name.is_none() {
            return;
        }
        if let Some(node) = &state.running {
            if !node.stop.is_closed() && node.hub == state.hub {
                return;
            }
        }
        stop(state.running.take()).await;
        let started = match link.call(app, "prepare_node", json!({ "renew": renew })).await {
            Ok(prepared) => {
                let _ = app.emit("local-node", &prepared["name"]);
                start(app, state.hub.clone())
            }
            Err(reason) => Err(reason),
        };
        match started {
            Ok(node) => state.running = Some(node),
            Err(reason) => report(app, reason),
        }
    }

    pub async fn stop(&self) {
        stop(self.state.lock().await.running.take()).await;
    }
}

async fn stop(node: Option<Running>) {
    if let Some(node) = node {
        // Neither fails unless the node has already ended.
        let _ = node.stop.send(());
        let _ = node.watcher.await;
    }
}

fn report(app: &AppHandle, reason: String) {
    let _ = app.emit("node-stopped", reason);
}

fn start(app: &AppHandle, hub: String) -> Result<Running, String> {
    let (log, log_path) = program::create_log(app, "node.log")?;
    let errors = log.try_clone().map_err(|error| error.to_string())?;
    let mut child = program::command()?
        .stdin(Stdio::null())
        .stdout(log)
        .stderr(errors)
        .spawn()
        .map_err(program::cannot_start)?;
    let tree = ProcessTree::of(&child)?;

    let (stop, stopped) = oneshot::channel();
    let app = app.clone();
    let watcher = tauri::async_runtime::spawn(async move {
        let exit = tokio::select! {
            status = child.wait() => Some(status),
            _ = stopped => None,
        };
        drop(tree);
        match exit {
            Some(status) => report(&app, exit_reason(status, &log_path)),
            None => {
                let _ = child.start_kill();
                let _ = child.wait().await;
            }
        }
    });
    Ok(Running { hub, stop, watcher })
}

/// The node prints why it gives up as its last line; one that was killed had no
/// chance to, so that line is only quoted as the last output.
fn exit_reason(status: std::io::Result<std::process::ExitStatus>, log_path: &Path) -> String {
    let status = match status {
        Ok(status) => status.to_string(),
        Err(error) => error.to_string(),
    };
    let log = std::fs::read(log_path).unwrap_or_default();
    let log = String::from_utf8_lossy(&log);
    let last = log.lines().rev().find(|line| !line.trim().is_empty()).unwrap_or("なし");
    format!("プログラムが終了しました（{status}）。最後の出力: {last}（記録: {}）", log_path.display())
}

/// Ends the node together with the sidecar it started. Windows closes the job
/// even when the app is killed, so no unseen node stays behind to compete with
/// the next one for the same id.
struct ProcessTree {
    #[cfg(windows)]
    _job: win32job::Job,
}

impl ProcessTree {
    #[cfg(windows)]
    fn of(child: &Child) -> Result<Self, String> {
        let mut limits = win32job::ExtendedLimitInfo::new();
        limits.limit_kill_on_job_close();
        let job = win32job::Job::create_with_limit_info(&limits).map_err(|error| error.to_string())?;
        if let Some(handle) = child.raw_handle() {
            job.assign_process(handle as isize).map_err(|error| error.to_string())?;
        }
        Ok(Self { _job: job })
    }

    #[cfg(not(windows))]
    fn of(_: &Child) -> Result<Self, String> {
        Ok(Self {})
    }
}
