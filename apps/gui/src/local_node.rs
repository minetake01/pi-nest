//! Supervises the bundled local `@pi-nest/node` process.
//!
//! The node already reconnects its WebSocket and persists its own epoch. This
//! supervisor owns the process lifecycle only: spawn, watch, back off, and make
//! sure a GUI crash cannot leave the node (or the tools it spawned) behind.

use std::fs::{self, File, OpenOptions};
use std::io::Write;
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::mpsc::{self, Receiver, Sender};
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant};

use rune::Waker;

use crate::config::{
    HubEndpoints, SessionMonitorType, StartupConfig, validate_session_monitor_api_key,
    validate_session_monitor_connection,
};

const BACKOFF_SECONDS: [u64; 6] = [1, 2, 4, 8, 16, 30];
const MAX_RAPID_FAILURES: u32 = 5;
const STABLE_AFTER: Duration = Duration::from_secs(60);
const MAX_LOG_BYTES: u64 = 5 * 1024 * 1024;
const SESSION_MONITOR_ENV_KEYS: [&str; 4] = [
    "PI_NEST_SESSION_MONITOR_TYPE",
    "PI_NEST_SESSION_MONITOR_BASE_URL",
    "PI_NEST_SESSION_MONITOR_MODEL",
    "PI_NEST_SESSION_MONITOR_API_KEY",
];

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum LocalNodeStatus {
    Disabled(String),
    Waiting(String),
    Starting,
    Running {
        pid: u32,
        restarts: u32,
    },
    Backoff {
        attempt: u32,
        seconds: u64,
        last_exit: Option<i32>,
    },
    Failed(String),
    Stopping,
}

impl LocalNodeStatus {
    pub fn summary(&self) -> String {
        match self {
            Self::Disabled(reason) => format!("無効 ({reason})"),
            Self::Waiting(reason) => format!("設定待ち: {reason}"),
            Self::Starting => "起動中".to_owned(),
            // `restarts` counts starts; the first is not a restart.
            Self::Running { pid, restarts } => format!(
                "稼働中 · pid {pid} · 再起動 {} 回",
                restarts.saturating_sub(1)
            ),
            Self::Backoff {
                attempt,
                seconds,
                last_exit,
            } => match last_exit {
                Some(code) => format!("起動失敗 {attempt} 回目 (exit {code}) · 再試行 {seconds}s"),
                None => format!("起動失敗 {attempt} 回目 · 再試行 {seconds}s"),
            },
            Self::Failed(message) => format!("停止: {message}"),
            Self::Stopping => "停止中".to_owned(),
        }
    }

    /// A node that refused to start, or keeps failing: the status is drawn in
    /// the warning ink, so "the node is not running" is said where a person
    /// looks, not only in the log file.
    pub fn is_failing(&self) -> bool {
        matches!(self, Self::Failed(_) | Self::Backoff { .. })
    }

    pub fn can_restart(&self) -> bool {
        !matches!(self, Self::Disabled(_) | Self::Stopping)
    }
}

#[derive(Clone, Debug)]
pub struct LocalNodeEvent {
    pub status: LocalNodeStatus,
}

enum NodeCommand {
    Restart(Box<NodeConfig>),
    Stop,
}

pub struct LocalNodeHandle {
    commands: Sender<NodeCommand>,
    events: Receiver<LocalNodeEvent>,
    join: Option<JoinHandle<()>>,
}

impl LocalNodeHandle {
    pub fn start(config: NodeConfig, waker: Waker) -> Self {
        let (command_tx, command_rx) = mpsc::channel();
        let (event_tx, event_rx) = mpsc::channel();
        let join = thread::Builder::new()
            .name("pinest-local-node".to_owned())
            .spawn(move || supervise(config, command_rx, event_tx, waker))
            .expect("local node supervisor thread");
        Self {
            commands: command_tx,
            events: event_rx,
            join: Some(join),
        }
    }

    pub fn restart(&self, config: NodeConfig) {
        let _ = self.commands.send(NodeCommand::Restart(Box::new(config)));
    }

    pub fn drain(&self) -> Vec<LocalNodeEvent> {
        let mut events = Vec::new();
        while let Ok(event) = self.events.try_recv() {
            events.push(event);
        }
        events
    }

    pub fn stop(mut self) {
        let _ = self.commands.send(NodeCommand::Stop);
        if let Some(join) = self.join.take() {
            let _ = join.join();
        }
    }
}

impl Drop for LocalNodeHandle {
    fn drop(&mut self) {
        let _ = self.commands.send(NodeCommand::Stop);
        if let Some(join) = self.join.take() {
            let _ = join.join();
        }
    }
}

pub struct NodeConfig {
    pub repo_root: PathBuf,
    pub script: PathBuf,
    pub node_bin: String,
    pub hub_url: String,
    pub token: String,
    pub node_id: String,
    pub state_dir: Option<PathBuf>,
    pub observer_mode: Option<String>,
    pub observer_model: Option<String>,
    pub approval_mode: Option<String>,
    pub guard_allow: Option<String>,
    /// Set only while Session Monitor is enabled. The API key reaches the node
    /// through its environment and is never written to the log or settings.
    pub session_monitor: Option<SessionMonitorEnv>,
    pub log_path: PathBuf,
}

pub struct SessionMonitorEnv {
    pub kind: SessionMonitorType,
    pub base_url: String,
    pub model: String,
    pub api_key: String,
}

impl NodeConfig {
    pub fn build(startup: &StartupConfig, endpoints: &HubEndpoints) -> Result<Self, String> {
        let token = startup
            .node_token
            .clone()
            .filter(|token| !token.trim().is_empty())
            .ok_or_else(|| {
                "node token (tokens.node / PI_NEST_NODE_TOKEN) がありません".to_owned()
            })?;
        let repo_root = repo_root(startup.repo_root.as_deref());
        let script = repo_root
            .join("packages")
            .join("node")
            .join("dist")
            .join("main.js");
        if !script.is_file() {
            return Err(format!(
                "PiNest node が見つかりません: {} (pnpm build が必要です)",
                script.display()
            ));
        }
        let session_monitor = session_monitor_env(startup)?;
        Ok(Self {
            repo_root,
            script,
            node_bin: startup
                .node_bin
                .clone()
                .filter(|value| !value.trim().is_empty())
                .unwrap_or_else(|| "node".to_owned()),
            hub_url: endpoints.http_base.clone(),
            token,
            node_id: node_id(startup.node_id.as_deref()),
            state_dir: startup.node_state_dir.clone().map(PathBuf::from),
            observer_mode: startup.observer_mode.clone(),
            observer_model: startup.observer_model.clone(),
            approval_mode: startup.approval_mode.clone(),
            guard_allow: startup.guard_allow.clone(),
            session_monitor,
            log_path: log_path(),
        })
    }

    pub fn env(&self) -> Vec<(String, String)> {
        let mut env = vec![
            ("PI_NEST_HUB_URL".to_owned(), self.hub_url.clone()),
            ("PI_NEST_HUB_TOKEN".to_owned(), self.token.clone()),
            ("PI_NEST_NODE_ID".to_owned(), self.node_id.clone()),
        ];
        if let Some(state_dir) = &self.state_dir {
            env.push((
                "PI_NEST_NODE_STATE_DIR".to_owned(),
                state_dir.display().to_string(),
            ));
        }
        if let Some(mode) = &self.observer_mode {
            env.push(("PI_NEST_NODE_OBSERVER_MODE".to_owned(), mode.clone()));
        }
        if let Some(model) = &self.observer_model {
            env.push(("PI_NEST_NODE_OBSERVER_MODEL".to_owned(), model.clone()));
        }
        if let Some(mode) = &self.approval_mode {
            env.push(("PI_NEST_NODE_APPROVAL_MODE".to_owned(), mode.clone()));
        }
        if let Some(allow) = &self.guard_allow {
            env.push(("PI_NEST_NODE_GUARD_ALLOW".to_owned(), allow.clone()));
        }
        if let Some(monitor) = &self.session_monitor {
            env.push((
                "PI_NEST_SESSION_MONITOR_TYPE".to_owned(),
                monitor.kind.env_value().to_owned(),
            ));
            env.push((
                "PI_NEST_SESSION_MONITOR_BASE_URL".to_owned(),
                monitor.base_url.clone(),
            ));
            env.push((
                "PI_NEST_SESSION_MONITOR_MODEL".to_owned(),
                monitor.model.clone(),
            ));
            env.push((
                "PI_NEST_SESSION_MONITOR_API_KEY".to_owned(),
                monitor.api_key.clone(),
            ));
        }
        env
    }
}

/// The environment the node needs for Session Monitor, or nothing while it is
/// off. Enabled means all four values are present; the failure names a missing
/// field but never the key itself.
fn session_monitor_env(startup: &StartupConfig) -> Result<Option<SessionMonitorEnv>, String> {
    let settings = &startup.settings;
    if !settings.session_monitor_enabled {
        return Ok(None);
    }
    let kind = settings.session_monitor_type;
    let base_url = settings.session_monitor_base_url(kind).trim().to_owned();
    let model = settings.session_monitor_model(kind).trim().to_owned();
    validate_session_monitor_connection(kind, &base_url, &model)
        .and_then(|()| validate_session_monitor_api_key(kind, startup.session_monitor_key(kind)))
        .map_err(|error| format!("セッション監視を有効にできません: {error}"))?;
    Ok(Some(SessionMonitorEnv {
        kind,
        base_url,
        model,
        api_key: startup
            .session_monitor_key(kind)
            .map(str::trim)
            .unwrap_or("")
            .to_owned(),
    }))
}

fn supervise(
    mut config: NodeConfig,
    commands: Receiver<NodeCommand>,
    events: Sender<LocalNodeEvent>,
    waker: Waker,
) {
    let send = |status: LocalNodeStatus| {
        let _ = events.send(LocalNodeEvent { status });
        (waker)();
    };

    let mut job = match Job::create() {
        Ok(job) => Some(job),
        Err(error) => {
            send(LocalNodeStatus::Failed(format!(
                "Job Object を作成できません: {error}"
            )));
            None
        }
    };
    let mut child: Option<Child> = None;
    let mut started_at: Option<Instant> = None;
    let mut attempt = 0u32;
    let mut rapid_failures = 0u32;
    let mut restarts = 0u32;
    let mut next_spawn = Instant::now();
    let mut failed = job.is_none();

    loop {
        if let Some(process) = child.as_mut() {
            match process.try_wait() {
                Ok(Some(status)) => {
                    let ran_for = started_at
                        .take()
                        .map(|started| started.elapsed())
                        .unwrap_or_default();
                    child = None;
                    if let Some(job) = &job {
                        job.terminate();
                    }
                    if ran_for >= STABLE_AFTER {
                        attempt = 0;
                        rapid_failures = 0;
                    } else {
                        rapid_failures += 1;
                    }
                    if exceeded_rapid_failures(rapid_failures) {
                        failed = true;
                        send(LocalNodeStatus::Failed(format!(
                            "連続 {rapid_failures} 回の即時終了 (exit {})",
                            status.code().unwrap_or(-1)
                        )));
                    } else {
                        attempt += 1;
                        let seconds = backoff_seconds(attempt);
                        next_spawn = Instant::now() + Duration::from_secs(seconds);
                        send(LocalNodeStatus::Backoff {
                            attempt,
                            seconds,
                            last_exit: status.code(),
                        });
                    }
                }
                Ok(None) => {}
                Err(error) => {
                    child = None;
                    if let Some(job) = &job {
                        job.terminate();
                    }
                    failed = true;
                    send(LocalNodeStatus::Failed(format!(
                        "プロセスの状態を取得できません: {error}"
                    )));
                }
            }
        }

        if child.is_none() && !failed && Instant::now() >= next_spawn {
            if job.is_none() {
                match Job::create() {
                    Ok(created) => job = Some(created),
                    Err(error) => {
                        failed = true;
                        send(LocalNodeStatus::Failed(format!(
                            "Job Object を作成できません: {error}"
                        )));
                    }
                }
            }
            if !failed {
                match spawn(&config) {
                    Ok(mut process) => {
                        if let Some(job) = &job
                            && let Err(error) = job.assign(&process)
                        {
                            let _ = process.kill();
                            let _ = process.wait();
                            failed = true;
                            send(LocalNodeStatus::Failed(format!(
                                "Job Object に割り当てられません: {error}"
                            )));
                        }
                        if !failed {
                            let pid = process.id();
                            restarts = restarts.saturating_add(1);
                            started_at = Some(Instant::now());
                            child = Some(process);
                            send(LocalNodeStatus::Running { pid, restarts });
                        }
                    }
                    Err(error) => {
                        rapid_failures += 1;
                        if exceeded_rapid_failures(rapid_failures) {
                            failed = true;
                            send(LocalNodeStatus::Failed(format!(
                                "起動に {rapid_failures} 回失敗: {error}"
                            )));
                        } else {
                            attempt += 1;
                            let seconds = backoff_seconds(attempt);
                            next_spawn = Instant::now() + Duration::from_secs(seconds);
                            send(LocalNodeStatus::Backoff {
                                attempt,
                                seconds,
                                last_exit: None,
                            });
                        }
                    }
                }
            }
        }

        match commands.recv_timeout(Duration::from_millis(100)) {
            Ok(NodeCommand::Restart(next)) => {
                if let Some(job) = &job {
                    job.terminate();
                }
                if let Some(mut process) = child.take() {
                    let _ = process.wait();
                }
                config = *next;
                attempt = 0;
                rapid_failures = 0;
                failed = false;
                started_at = None;
                next_spawn = Instant::now();
                send(LocalNodeStatus::Starting);
            }
            Ok(NodeCommand::Stop) => {
                send(LocalNodeStatus::Stopping);
                if let Some(job) = &job {
                    job.terminate();
                }
                if let Some(mut process) = child.take() {
                    let _ = process.wait();
                }
                break;
            }
            Err(mpsc::RecvTimeoutError::Timeout) => {}
            Err(mpsc::RecvTimeoutError::Disconnected) => {
                if let Some(job) = &job {
                    job.terminate();
                }
                if let Some(mut process) = child.take() {
                    let _ = process.wait();
                }
                break;
            }
        }
    }
}

fn spawn(config: &NodeConfig) -> Result<Child, String> {
    let log = open_log(&config.log_path);
    let mut command = Command::new(&config.node_bin);
    // Session Monitor values come only from this GUI's settings. A value in
    // the launching shell must not make a disabled monitor look enabled.
    for key in SESSION_MONITOR_ENV_KEYS {
        command.env_remove(key);
    }
    command
        .arg(&config.script)
        .current_dir(&config.repo_root)
        .envs(config.env())
        .stdin(Stdio::null());
    if let Some(log) = log {
        let stderr = log
            .try_clone()
            .map(Stdio::from)
            .unwrap_or_else(|_| Stdio::null());
        command.stdout(Stdio::from(log)).stderr(stderr);
    } else {
        command.stdout(Stdio::null()).stderr(Stdio::null());
    }
    #[cfg(windows)]
    {
        use std::os::windows::process::CommandExt;
        use windows_sys::Win32::System::Threading::CREATE_NO_WINDOW;
        command.creation_flags(CREATE_NO_WINDOW);
    }
    command.spawn().map_err(|error| format!("spawn: {error}"))
}

fn open_log(path: &Path) -> Option<File> {
    if let Some(parent) = path.parent() {
        let _ = fs::create_dir_all(parent);
    }
    if let Ok(metadata) = fs::metadata(path)
        && metadata.len() > MAX_LOG_BYTES
    {
        let backup = path.with_file_name("pi-node.1.log");
        let _ = fs::remove_file(&backup);
        let _ = fs::rename(path, backup);
    }
    let mut file = OpenOptions::new()
        .create(true)
        .append(true)
        .open(path)
        .ok()?;
    let _ = writeln!(
        file,
        "\n--- {} local pi-node start ---",
        chrono::Local::now().format("%Y-%m-%d %H:%M:%S")
    );
    Some(file)
}

fn repo_root(configured: Option<&str>) -> PathBuf {
    let candidate = configured
        .map(PathBuf::from)
        .unwrap_or_else(|| PathBuf::from(env!("CARGO_MANIFEST_DIR")).join("../.."));
    fs::canonicalize(&candidate).unwrap_or(candidate)
}

/// The id the local node registers under, as the supervisor starts it.
pub fn local_node_id(startup: &StartupConfig) -> String {
    node_id(startup.node_id.as_deref())
}

fn node_id(configured: Option<&str>) -> String {
    match configured.map(str::trim).filter(|value| !value.is_empty()) {
        Some(value) => sanitize_node_id(value),
        None => format!("gui-{}", hostname()),
    }
}

fn hostname() -> String {
    std::env::var("COMPUTERNAME")
        .or_else(|_| std::env::var("HOSTNAME"))
        .map(|value| sanitize_node_id(&value))
        .unwrap_or_else(|_| "local".to_owned())
}

pub fn sanitize_node_id(value: &str) -> String {
    let mut out = String::new();
    for ch in value.chars() {
        let ch = ch.to_ascii_lowercase();
        if ch.is_ascii_alphanumeric() || matches!(ch, '.' | '_' | '-') {
            out.push(ch);
        } else {
            out.push('-');
        }
        if out.len() >= 64 {
            break;
        }
    }
    let out = out.trim_matches('-').to_owned();
    if out.is_empty() {
        "local".to_owned()
    } else {
        out
    }
}

/// Where the supervised node writes its log.
pub fn log_path() -> PathBuf {
    std::env::var_os("PI_NEST_LOG_DIR")
        .map(PathBuf::from)
        .or_else(|| {
            std::env::var_os("USERPROFILE")
                .or_else(|| std::env::var_os("HOME"))
                .map(PathBuf::from)
        })
        .map(|home| home.join(".pi-nest").join("logs").join("pi-node.log"))
        .unwrap_or_else(|| std::env::temp_dir().join("pinest-gui").join("pi-node.log"))
}

/// The node binary and script the auth commands run against. The same
/// resolution as the supervised node, so the credential lands in the dir the
/// running node reads.
fn auth_command(startup: &StartupConfig) -> Result<(PathBuf, PathBuf), String> {
    let repo_root = repo_root(startup.repo_root.as_deref());
    let script = repo_root
        .join("packages")
        .join("node")
        .join("dist")
        .join("main.js");
    if !script.is_file() {
        return Err(format!(
            "PiNest node が見つかりません: {} (pnpm build が必要です)",
            script.display()
        ));
    }
    let node_bin = startup
        .node_bin
        .clone()
        .filter(|value| !value.trim().is_empty())
        .unwrap_or_else(|| "node".to_owned());
    Ok((PathBuf::from(node_bin), script))
}

impl crate::config::StartupConfig {
    fn agent_dir_override(&self) -> Option<String> {
        crate::config::agent_dir_override()
    }
}

fn auth_env(startup: &crate::config::StartupConfig) -> Vec<(String, String)> {
    let mut env = Vec::new();
    if let Some(dir) = &startup.node_state_dir {
        env.push(("PI_NEST_NODE_STATE_DIR".to_owned(), dir.clone()));
    }
    if let Some(dir) = startup.agent_dir_override() {
        env.push(("PI_NEST_NODE_AGENT_DIR".to_owned(), dir));
    }
    env
}

/**
 * Runs `pi-nest-node auth set <provider>` with the key on stdin. The key
 * never touches argv, the environment, or a file this app writes; the node's
 * own credential storage locks and persists it.
 */
pub fn run_auth_set(provider: &str, key: &str) -> Result<(), String> {
    let startup = startup_snapshot();
    let (node_bin, script) = auth_command(&startup)?;
    use std::io::Write;
    use std::process::{Command, Stdio};
    let mut child = Command::new(&node_bin)
        .arg(&script)
        .arg("auth")
        .arg("set")
        .arg(provider)
        .envs(auth_env(&startup))
        .stdin(Stdio::piped())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|error| format!("auth: {error}"))?;
    if let Some(mut stdin) = child.stdin.take() {
        stdin
            .write_all(key.as_bytes())
            .map_err(|error| format!("auth: {error}"))?;
    }
    let output = child
        .wait_with_output()
        .map_err(|error| format!("auth: {error}"))?;
    if output.status.success() {
        Ok(())
    } else {
        Err(String::from_utf8_lossy(&output.stderr).trim().to_owned())
    }
}

/// Runs `pi-nest-node auth remove <provider>`.
pub fn run_auth_remove(provider: &str) -> Result<(), String> {
    let startup = startup_snapshot();
    let (node_bin, script) = auth_command(&startup)?;
    use std::process::{Command, Stdio};
    let output = Command::new(&node_bin)
        .arg(&script)
        .arg("auth")
        .arg("remove")
        .arg(provider)
        .envs(auth_env(&startup))
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped())
        .output()
        .map_err(|error| format!("auth: {error}"))?;
    if output.status.success() {
        Ok(())
    } else {
        Err(String::from_utf8_lossy(&output.stderr).trim().to_owned())
    }
}

/// The startup config the auth commands need, re-read from the same sources
/// the app started with. `StartupConfig` is not cloneable into a static, so a
/// fresh read is simpler than threading it through.
fn startup_snapshot() -> StartupConfig {
    crate::config::load_startup()
}

pub fn backoff_seconds(attempt: u32) -> u64 {
    let index = attempt
        .saturating_sub(1)
        .min(BACKOFF_SECONDS.len() as u32 - 1) as usize;
    BACKOFF_SECONDS[index]
}

pub fn exceeded_rapid_failures(count: u32) -> bool {
    count >= MAX_RAPID_FAILURES
}

#[cfg(windows)]
struct Job {
    handle: windows_sys::Win32::Foundation::HANDLE,
}

#[cfg(windows)]
impl Job {
    fn create() -> Result<Self, String> {
        use windows_sys::Win32::System::JobObjects::{
            CreateJobObjectW, JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE,
            JOBOBJECT_EXTENDED_LIMIT_INFORMATION, JobObjectExtendedLimitInformation,
            SetInformationJobObject,
        };
        // SAFETY: null security attributes/name request an unnamed, non-inheritable
        // job; the returned handle is checked before it is stored.
        let handle = unsafe { CreateJobObjectW(std::ptr::null(), std::ptr::null()) };
        if handle.is_null() {
            return Err(std::io::Error::last_os_error().to_string());
        }
        let mut info: JOBOBJECT_EXTENDED_LIMIT_INFORMATION = unsafe { std::mem::zeroed() };
        info.BasicLimitInformation.LimitFlags = JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE;
        // SAFETY: `info` is a fully initialized fixed-layout structure and the
        // length matches its type.
        let ok = unsafe {
            SetInformationJobObject(
                handle,
                JobObjectExtendedLimitInformation,
                &info as *const _ as *const core::ffi::c_void,
                std::mem::size_of::<JOBOBJECT_EXTENDED_LIMIT_INFORMATION>() as u32,
            )
        };
        if ok == 0 {
            // SAFETY: `handle` is owned by this function and no longer used.
            unsafe { windows_sys::Win32::Foundation::CloseHandle(handle) };
            return Err(std::io::Error::last_os_error().to_string());
        }
        Ok(Self { handle })
    }

    fn assign(&self, child: &Child) -> Result<(), String> {
        use std::os::windows::io::AsRawHandle;
        use windows_sys::Win32::System::JobObjects::AssignProcessToJobObject;
        // SAFETY: the child handle is live for the duration of the call; the job
        // handle is owned by `self`.
        let ok = unsafe { AssignProcessToJobObject(self.handle, child.as_raw_handle() as _) };
        if ok == 0 {
            Err(std::io::Error::last_os_error().to_string())
        } else {
            Ok(())
        }
    }

    fn terminate(&self) {
        // SAFETY: `self.handle` is a live job handle owned by `self`.
        unsafe {
            windows_sys::Win32::System::JobObjects::TerminateJobObject(self.handle, 1);
        }
    }
}

#[cfg(windows)]
impl Drop for Job {
    fn drop(&mut self) {
        // SAFETY: the handle is owned by `self` and closed exactly once.
        unsafe { windows_sys::Win32::Foundation::CloseHandle(self.handle) };
    }
}

#[cfg(not(windows))]
struct Job;

#[cfg(not(windows))]
impl Job {
    fn create() -> Result<Self, String> {
        Ok(Self)
    }
    fn assign(&self, _child: &Child) -> Result<(), String> {
        Ok(())
    }
    fn terminate(&self) {}
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::config::Settings;

    fn test_node() -> NodeConfig {
        NodeConfig {
            repo_root: PathBuf::from("C:/repo"),
            script: PathBuf::from("C:/repo/packages/node/dist/main.js"),
            node_bin: "node".to_owned(),
            hub_url: "http://127.0.0.1:8080".to_owned(),
            token: "node-token".to_owned(),
            node_id: "gui-test".to_owned(),
            state_dir: Some(PathBuf::from("C:/state")),
            observer_mode: Some("active".to_owned()),
            observer_model: Some("provider/model".to_owned()),
            approval_mode: Some("auto_safe".to_owned()),
            guard_allow: Some("git.push".to_owned()),
            session_monitor: Some(SessionMonitorEnv {
                kind: SessionMonitorType::Llm,
                base_url: "https://llm.example.com/v1".to_owned(),
                model: "monitor-model".to_owned(),
                api_key: "monitor-secret".to_owned(),
            }),
            log_path: PathBuf::from("C:/logs/pi-node.log"),
        }
    }

    #[test]
    fn node_env_uses_the_node_token_and_observer_settings_only() {
        let env = test_node().env();
        assert!(env.contains(&("PI_NEST_HUB_TOKEN".to_owned(), "node-token".to_owned())));
        assert!(env.contains(&("PI_NEST_NODE_ID".to_owned(), "gui-test".to_owned())));
        assert!(env.contains(&("PI_NEST_NODE_STATE_DIR".to_owned(), "C:/state".to_owned())));
        assert!(env.contains(&("PI_NEST_NODE_OBSERVER_MODE".to_owned(), "active".to_owned())));
        assert!(env.contains(&(
            "PI_NEST_NODE_APPROVAL_MODE".to_owned(),
            "auto_safe".to_owned()
        )));
        assert!(env.contains(&(
            "PI_NEST_NODE_OBSERVER_MODEL".to_owned(),
            "provider/model".to_owned()
        )));
        assert!(!env.iter().any(|(key, _)| key == "PI_NEST_UI_TOKEN"));
        assert!(!env.iter().any(|(key, _)| key == "PI_NEST_HUB_WS_URL"));
    }

    #[test]
    fn session_monitor_env_uses_the_selected_type_and_omits_it_when_disabled() {
        let env = test_node().env();
        assert!(env.contains(&("PI_NEST_SESSION_MONITOR_TYPE".to_owned(), "llm".to_owned())));
        assert!(env.contains(&(
            "PI_NEST_SESSION_MONITOR_BASE_URL".to_owned(),
            "https://llm.example.com/v1".to_owned()
        )));
        assert!(env.contains(&(
            "PI_NEST_SESSION_MONITOR_MODEL".to_owned(),
            "monitor-model".to_owned()
        )));
        assert!(env.contains(&(
            "PI_NEST_SESSION_MONITOR_API_KEY".to_owned(),
            "monitor-secret".to_owned()
        )));
        assert_eq!(
            env.iter()
                .filter(|(_, value)| value == "monitor-secret")
                .count(),
            1
        );

        let mut decision = test_node();
        decision.session_monitor = Some(SessionMonitorEnv {
            kind: SessionMonitorType::Decision,
            base_url: "http://127.0.0.1:9000/v1".to_owned(),
            model: "decision-model".to_owned(),
            api_key: "decision-secret".to_owned(),
        });
        let env = decision.env();
        assert!(env.contains(&(
            "PI_NEST_SESSION_MONITOR_TYPE".to_owned(),
            "decision".to_owned()
        )));
        assert!(env.contains(&(
            "PI_NEST_SESSION_MONITOR_BASE_URL".to_owned(),
            "http://127.0.0.1:9000/v1".to_owned()
        )));
        assert!(env.contains(&(
            "PI_NEST_SESSION_MONITOR_MODEL".to_owned(),
            "decision-model".to_owned()
        )));
        assert!(env.contains(&(
            "PI_NEST_SESSION_MONITOR_API_KEY".to_owned(),
            "decision-secret".to_owned()
        )));

        let mut disabled = test_node();
        disabled.session_monitor = None;
        let env = disabled.env();
        for key in [
            "PI_NEST_SESSION_MONITOR_TYPE",
            "PI_NEST_SESSION_MONITOR_BASE_URL",
            "PI_NEST_SESSION_MONITOR_MODEL",
            "PI_NEST_SESSION_MONITOR_API_KEY",
        ] {
            assert!(
                !env.iter().any(|(name, _)| name == key),
                "{key} must not be passed while Session Monitor is off"
            );
        }
    }

    #[test]
    fn session_monitor_env_is_built_only_when_enabled_with_all_fields() {
        let mut startup = StartupConfig {
            settings: Settings::default(),
            ..StartupConfig::default()
        };
        startup.settings.session_monitor_type = SessionMonitorType::Decision;
        startup.settings.session_monitor_decision_base_url =
            "https://decision.example.com/v1".to_owned();
        startup.settings.session_monitor_decision_model = "decision-model".to_owned();
        startup.session_monitor_llm_key = Some("llm-key".to_owned());
        startup.session_monitor_decision_key = Some("decision-key".to_owned());

        assert!(
            session_monitor_env(&startup)
                .expect("disabled succeeds")
                .is_none()
        );

        startup.settings.session_monitor_enabled = true;
        let monitor = session_monitor_env(&startup)
            .expect("enabled succeeds")
            .expect("enabled passes values");
        assert_eq!(monitor.kind, SessionMonitorType::Decision);
        assert_eq!(monitor.base_url, "https://decision.example.com/v1");
        assert_eq!(monitor.model, "decision-model");
        assert_eq!(monitor.api_key, "decision-key");

        startup.session_monitor_decision_key = None;
        let error = session_monitor_env(&startup)
            .err()
            .expect("a missing key is refused");
        assert!(error.contains("API キー"));
        assert!(!error.contains("decision-key"));

        startup.session_monitor_decision_key = Some("decision-key".to_owned());
        startup.settings.session_monitor_decision_base_url =
            "ftp://decision.example.com".to_owned();
        let error = session_monitor_env(&startup)
            .err()
            .expect("a non-http URL is refused");
        assert!(error.contains("http://"));
        assert!(!error.contains("decision-key"));
    }

    #[test]
    fn observer_and_guard_env_is_inherited_when_absent() {
        let mut node = test_node();
        node.observer_mode = None;
        node.observer_model = None;
        node.approval_mode = None;
        node.guard_allow = None;
        let env = node.env();
        for key in [
            "PI_NEST_NODE_OBSERVER_MODE",
            "PI_NEST_NODE_OBSERVER_MODEL",
            "PI_NEST_NODE_APPROVAL_MODE",
            "PI_NEST_NODE_GUARD_ALLOW",
        ] {
            assert!(
                !env.iter().any(|(name, _)| name == key),
                "{key} should be inherited"
            );
        }
    }

    #[test]
    fn node_ids_are_stable_and_safe() {
        assert_eq!(sanitize_node_id(" My PC "), "my-pc");
        assert_eq!(sanitize_node_id("***"), "local");
        assert_eq!(sanitize_node_id("A_B.C-D"), "a_b.c-d");
    }

    #[test]
    fn backoff_caps_at_thirty_seconds() {
        assert_eq!(backoff_seconds(1), 1);
        assert_eq!(backoff_seconds(2), 2);
        assert_eq!(backoff_seconds(3), 4);
        assert_eq!(backoff_seconds(4), 8);
        assert_eq!(backoff_seconds(5), 16);
        assert_eq!(backoff_seconds(6), 30);
        assert_eq!(backoff_seconds(99), 30);
        assert!(!exceeded_rapid_failures(4));
        assert!(exceeded_rapid_failures(5));
    }

    #[test]
    fn status_summaries_are_stable_for_tray_and_sidebar() {
        assert_eq!(LocalNodeStatus::Starting.summary(), "起動中");
        assert_eq!(
            LocalNodeStatus::Running {
                pid: 12,
                restarts: 1
            }
            .summary(),
            "稼働中 · pid 12 · 再起動 0 回"
        );
        assert!(
            LocalNodeStatus::Disabled("--no-local-node".to_owned())
                .summary()
                .contains("無効")
        );
        assert_eq!(
            LocalNodeStatus::Backoff {
                attempt: 2,
                seconds: 2,
                last_exit: Some(1)
            }
            .summary(),
            "起動失敗 2 回目 (exit 1) · 再試行 2s"
        );
        assert!(
            LocalNodeStatus::Backoff {
                attempt: 2,
                seconds: 2,
                last_exit: None
            }
            .summary()
            .contains("2s")
        );
        // A failing status is drawn in the warning ink, so a node that keeps
        // dying is said where a person looks.
        assert!(
            LocalNodeStatus::Backoff {
                attempt: 1,
                seconds: 1,
                last_exit: None
            }
            .is_failing()
        );
        assert!(LocalNodeStatus::Failed("Hub rejected nodes.status".to_owned()).is_failing());
        assert!(
            !LocalNodeStatus::Running {
                pid: 1,
                restarts: 1
            }
            .is_failing()
        );
    }
}
