//! Phonon-2.5 on Apple silicon, through Fermion's MLX runtime.
//!
//! Phonon-2.5 is an MLX model. The supported way to run it is the
//! `fermion-research[mlx]` command, which owns the model layout, the tokenizer
//! and the Metal graph. The app therefore manages a private `uv` tool
//! environment under its data directory, downloads the model through the same
//! command, and keeps `fermion serve` alive between utterances so the model
//! loads once rather than on every sentence.

use std::fs::{self, File};
use std::io::{BufRead, BufReader};
use std::net::TcpListener;
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use super::{download, voice_dir, wav};

const FERMION_VERSION: &str = "0.2.15";
const MODEL: &str = "phonon-2.5";
const MODEL_REPO: &str = "FermionResearch__Phonon-2.5";

pub fn supported() -> bool {
    cfg!(all(target_os = "macos", target_arch = "aarch64"))
}

fn root() -> PathBuf {
    voice_dir().join("phonon")
}

fn uv_bin() -> PathBuf {
    root().join("uv").join("uv")
}

fn fermion_bin() -> PathBuf {
    root().join("bin").join("fermion")
}

fn cache_dir() -> PathBuf {
    root().join("cache")
}

fn hf_dir() -> PathBuf {
    root().join("hf")
}

fn model_root() -> PathBuf {
    cache_dir().join("speech").join(MODEL_REPO)
}

fn temporary_dir() -> PathBuf {
    root().join("tmp")
}

fn pid_path() -> PathBuf {
    root().join("serve.pid")
}

/// Kill a server left by this app if it is still ours. The PID file is
/// written by [`PhononServer::start`]; `ps` confirms the command before the
/// signal, so a reused PID does not take an unrelated process down.
pub fn kill_running() {
    let Ok(text) = fs::read_to_string(pid_path()) else {
        return;
    };
    let _ = fs::remove_file(pid_path());
    let Ok(pid) = text.trim().parse::<u32>() else {
        return;
    };
    #[cfg(unix)]
    {
        let output = Command::new("/bin/ps")
            .args(["-p", &pid.to_string(), "-o", "args="])
            .output();
        let ours = output
            .ok()
            .is_some_and(|output| String::from_utf8_lossy(&output.stdout).contains("fermion"));
        if ours {
            unsafe {
                libc::kill(pid as i32, libc::SIGKILL);
            }
        }
    }
    #[cfg(not(unix))]
    let _ = pid;
}

pub fn runtime_installed() -> bool {
    fermion_bin().is_file()
}

pub fn model_installed() -> bool {
    let Ok(entries) = fs::read_dir(model_root()) else {
        return false;
    };
    entries.flatten().any(|entry| {
        let directory = entry.path();
        directory.is_dir()
            && directory.join("config.json").is_file()
            && directory.join("packed_manifest.json").is_file()
    })
}

pub fn remove_model() -> Result<(), String> {
    let directory = model_root();
    if directory.exists() {
        fs::remove_dir_all(&directory)
            .map_err(|error| format!("{}: {error}", directory.display()))?;
    }
    Ok(())
}

/// Download the model if needed, installing the private runtime first.
pub fn ensure_model(on_line: &mut dyn FnMut(&str)) -> Result<(), String> {
    if !supported() {
        return Err("Phonon-2.5 は macOS (Apple Silicon) でのみ使えます".to_owned());
    }
    if model_installed() && runtime_installed() {
        return Ok(());
    }
    ensure_fermion(on_line)?;
    if model_installed() {
        return Ok(());
    }
    fs::create_dir_all(temporary_dir())
        .map_err(|error| format!("{}: {error}", temporary_dir().display()))?;
    let unused = temporary_dir().join("unused.wav");
    fs::write(&unused, wav::encode(&[0.0; 160]))
        .map_err(|error| format!("{}: {error}", unused.display()))?;
    let mut command = Command::new(fermion_bin());
    command.args([
        "transcribe",
        MODEL,
        "--download-only",
        &unused.to_string_lossy(),
    ]);
    apply_environment(&mut command);
    on_line("Phonon-2.5 のモデルをダウンロードしています…");
    run_streaming(&mut command, on_line)?;
    if !model_installed() {
        return Err("Phonon-2.5 のダウンロードは終わりましたが、モデルが見つかりません".to_owned());
    }
    Ok(())
}

fn ensure_fermion(on_line: &mut dyn FnMut(&str)) -> Result<(), String> {
    if fermion_bin().is_file() {
        return Ok(());
    }
    ensure_uv(on_line)?;
    on_line("Fermion (MLX) をこのアプリ専用の環境に導入しています…");
    let mut command = Command::new(uv_bin());
    command.args([
        "tool",
        "install",
        "--python",
        "3.12",
        &format!("fermion-research[mlx]=={FERMION_VERSION}"),
    ]);
    apply_environment(&mut command);
    run_streaming(&mut command, on_line)?;
    if !fermion_bin().is_file() {
        return Err(format!(
            "Fermion を導入しましたが、{} がありません",
            fermion_bin().display()
        ));
    }
    Ok(())
}

fn ensure_uv(on_line: &mut dyn FnMut(&str)) -> Result<(), String> {
    if uv_bin().is_file() {
        return Ok(());
    }
    let archive = root().join("uv.tar.gz");
    let (url, sha256) = uv_asset()?;
    on_line("uv をダウンロードしています…");
    download::fetch_if_missing(url, &archive, sha256, &mut |_, _| {})?;
    on_line("uv を展開しています…");
    let file = File::open(&archive).map_err(|error| format!("{}: {error}", archive.display()))?;
    let decoder = flate2::read::GzDecoder::new(file);
    let mut tar = tar::Archive::new(decoder);
    let temporary = root().join("uv-unpacking");
    if temporary.exists() {
        fs::remove_dir_all(&temporary)
            .map_err(|error| format!("{}: {error}", temporary.display()))?;
    }
    fs::create_dir_all(&temporary).map_err(|error| format!("{}: {error}", temporary.display()))?;
    let entries = tar
        .entries()
        .map_err(|error| format!("uv のアーカイブを読めません: {error}"))?;
    for entry in entries {
        let mut entry = entry.map_err(|error| format!("uv のアーカイブを読めません: {error}"))?;
        entry
            .unpack_in(&temporary)
            .map_err(|error| format!("uv のアーカイブを展開できません: {error}"))?;
    }
    let found = find_file(&temporary, "uv")
        .ok_or_else(|| "uv のアーカイブに実行ファイルがありません".to_owned())?;
    if let Some(parent) = uv_bin().parent() {
        fs::create_dir_all(parent).map_err(|error| format!("{}: {error}", parent.display()))?;
    }
    fs::rename(&found, uv_bin()).map_err(|error| {
        format!(
            "{} を {} に移動できません: {error}",
            found.display(),
            uv_bin().display()
        )
    })?;
    #[cfg(unix)]
    {
        use std::os::unix::fs::PermissionsExt;
        let mode = fs::metadata(uv_bin())
            .map(|metadata| metadata.permissions().mode())
            .unwrap_or(0o755);
        let _ = fs::set_permissions(uv_bin(), fs::Permissions::from_mode(mode | 0o111));
    }
    let _ = fs::remove_dir_all(&temporary);
    let _ = fs::remove_file(&archive);
    Ok(())
}

fn uv_asset() -> Result<(&'static str, &'static str), String> {
    #[cfg(all(target_os = "macos", target_arch = "aarch64"))]
    {
        return Ok((
            "https://github.com/astral-sh/uv/releases/download/0.13.12/uv-aarch64-apple-darwin.tar.gz",
            "d905e1a64548255c3ed1235fc933e5f7d0d5b7351d2b458c715d47577fe1412c",
        ));
    }
    #[allow(unreachable_code)]
    Err("この OS 向けの uv はありません".to_owned())
}

fn find_file(directory: &Path, name: &str) -> Option<PathBuf> {
    let mut pending = vec![directory.to_path_buf()];
    while let Some(directory) = pending.pop() {
        let entries = fs::read_dir(&directory).ok()?;
        for entry in entries.flatten() {
            let path = entry.path();
            if path.is_dir() {
                pending.push(path);
            } else if path
                .file_name()
                .and_then(|value| value.to_str())
                .is_some_and(|value| value == name)
            {
                return Some(path);
            }
        }
    }
    None
}

fn apply_environment(command: &mut Command) {
    command
        .env("UV_TOOL_DIR", root().join("tools"))
        .env("UV_TOOL_BIN_DIR", root().join("bin"))
        .env("UV_PYTHON_INSTALL_DIR", root().join("python"))
        .env("UV_CACHE_DIR", root().join("uv-cache"))
        .env("FERMION_CACHE_DIR", cache_dir())
        .env("HF_HOME", hf_dir());
    let mut paths = vec![root().join("bin")];
    if let Some(existing) = std::env::var_os("PATH") {
        paths.extend(std::env::split_paths(&existing));
    }
    if let Ok(joined) = std::env::join_paths(paths) {
        command.env("PATH", joined);
    }
}

fn run_streaming(command: &mut Command, on_line: &mut dyn FnMut(&str)) -> Result<(), String> {
    command
        .stdin(Stdio::null())
        .stdout(Stdio::null())
        .stderr(Stdio::piped());
    let mut child = command.spawn().map_err(|error| {
        format!(
            "{} を起動できません: {error}",
            command.get_program().to_string_lossy()
        )
    })?;
    let stderr = child
        .stderr
        .take()
        .ok_or_else(|| "標準エラーを読めません".to_owned())?;
    let reader = BufReader::new(stderr);
    let mut tail = std::collections::VecDeque::new();
    for line in reader.lines() {
        let line = line.map_err(|error| format!("出力を読めません: {error}"))?;
        on_line(&line);
        tail.push_back(line);
        if tail.len() > 8 {
            tail.pop_front();
        }
    }
    let status = child
        .wait()
        .map_err(|error| format!("終了を待てません: {error}"))?;
    if !status.success() {
        return Err(format!(
            "セットアップに失敗しました（{}）\n{}",
            status,
            tail.into_iter().collect::<Vec<_>>().join("\n")
        ));
    }
    Ok(())
}

pub struct PhononServer {
    child: Child,
    port: u16,
    key: String,
    log: PathBuf,
}

impl PhononServer {
    pub fn start(on_line: &mut dyn FnMut(&str)) -> Result<PhononServer, String> {
        ensure_model(on_line)?;
        let port = free_port()?;
        let key = random_key();
        let log = root().join("serve.log");
        if let Some(parent) = log.parent() {
            fs::create_dir_all(parent).map_err(|error| format!("{}: {error}", parent.display()))?;
        }
        let output = File::create(&log).map_err(|error| format!("{}: {error}", log.display()))?;
        let errors = output
            .try_clone()
            .map_err(|error| format!("{}: {error}", log.display()))?;
        let mut command = Command::new(fermion_bin());
        command.args([
            "serve",
            MODEL,
            "--host",
            "127.0.0.1",
            "--port",
            &port.to_string(),
            "--api-key",
            &key,
        ]);
        apply_environment(&mut command);
        command
            .stdin(Stdio::null())
            .stdout(Stdio::from(output))
            .stderr(Stdio::from(errors));
        on_line("Phonon-2.5 を読み込んでいます…");
        let child = command
            .spawn()
            .map_err(|error| format!("Fermion サーバーを起動できません: {error}"))?;
        let _ = fs::write(pid_path(), child.id().to_string());
        let mut server = PhononServer {
            child,
            port,
            key,
            log,
        };
        server.wait_until_ready(on_line)?;
        Ok(server)
    }

    fn wait_until_ready(&mut self, on_line: &mut dyn FnMut(&str)) -> Result<(), String> {
        let tls = ureq::tls::TlsConfig::builder()
            .provider(ureq::tls::TlsProvider::NativeTls)
            .build();
        let config = ureq::Agent::config_builder()
            .timeout_global(Some(Duration::from_secs(2)))
            .http_status_as_error(false)
            .tls_config(tls)
            .build();
        let agent: ureq::Agent = config.into();
        let url = format!("http://127.0.0.1:{}/health", self.port);
        let deadline = Instant::now() + Duration::from_secs(120);
        let mut last_note = Instant::now();
        while Instant::now() < deadline {
            if let Some(status) = self
                .child
                .try_wait()
                .map_err(|error| format!("Fermion サーバーの状態を読めません: {error}"))?
            {
                return Err(format!(
                    "Fermion サーバーが起動直後に終了しました（{status}）\n{}",
                    tail(&self.log, 12)
                ));
            }
            if let Ok(response) = agent.get(&url).call()
                && response.status().is_success()
            {
                return Ok(());
            }
            if last_note.elapsed() >= Duration::from_secs(5) {
                on_line("Phonon-2.5 の読み込みを待っています…");
                last_note = Instant::now();
            }
            std::thread::sleep(Duration::from_millis(500));
        }
        Err(format!(
            "Fermion サーバーが時間内に起動しませんでした\n{}",
            tail(&self.log, 12)
        ))
    }

    pub fn is_alive(&mut self) -> bool {
        matches!(self.child.try_wait(), Ok(None))
    }

    pub fn transcribe(
        &mut self,
        samples: &[f32],
        language: Option<&str>,
    ) -> Result<String, String> {
        if !self.is_alive() {
            return Err(format!(
                "Fermion サーバーが停止しています
{}",
                tail(&self.log, 12)
            ));
        }
        let temporary = temporary_dir();
        fs::create_dir_all(&temporary)
            .map_err(|error| format!("{}: {error}", temporary.display()))?;
        let path = temporary.join(format!(
            "{}-{}.wav",
            std::process::id(),
            SystemTime::now()
                .duration_since(UNIX_EPOCH)
                .map(|value| value.as_nanos())
                .unwrap_or_default()
        ));
        fs::write(&path, wav::encode(samples))
            .map_err(|error| format!("{}: {error}", path.display()))?;
        let result = self.post(&path, language);
        let _ = fs::remove_file(&path);
        result
    }

    fn post(&self, path: &Path, language: Option<&str>) -> Result<String, String> {
        use ureq::unversioned::multipart::{Form, Part};
        let audio = fs::read(path).map_err(|error| format!("{}: {error}", path.display()))?;
        let mut form = Form::new()
            .text("model", MODEL)
            .text("response_format", "json");
        if let Some(language) = language.map(str::trim).filter(|value| !value.is_empty()) {
            form = form.text("language", language);
        }
        let part = Part::bytes(&audio)
            .file_name("audio.wav")
            .mime_str("audio/wav")
            .map_err(|error| format!("音声の形式を作れません: {error}"))?;
        form = form.part("file", part);
        let tls = ureq::tls::TlsConfig::builder()
            .provider(ureq::tls::TlsProvider::NativeTls)
            .build();
        let config = ureq::Agent::config_builder()
            .timeout_global(Some(Duration::from_secs(300)))
            .http_status_as_error(false)
            .tls_config(tls)
            .build();
        let agent: ureq::Agent = config.into();
        let url = format!("http://127.0.0.1:{}/v1/audio/transcriptions", self.port);
        let mut response = agent
            .post(&url)
            .header("Authorization", &format!("Bearer {}", self.key))
            .send(form)
            .map_err(|error| format!("Fermion サーバーに接続できません: {error}"))?;
        let status = response.status().as_u16();
        let mut body = String::new();
        use std::io::Read;
        response
            .body_mut()
            .as_reader()
            .take(4 * 1024 * 1024)
            .read_to_string(&mut body)
            .map_err(|error| format!("Fermion の応答を読めません: {error}"))?;
        if !(200..300).contains(&status) {
            return Err(format!(
                "Fermion サーバーが HTTP {status} を返しました: {}",
                body.trim().chars().take(500).collect::<String>()
            ));
        }
        let value: serde_json::Value = serde_json::from_str(&body)
            .map_err(|error| format!("Fermion の応答が JSON ではありません: {error}"))?;
        value
            .get("text")
            .and_then(serde_json::Value::as_str)
            .map(str::to_owned)
            .ok_or_else(|| "Fermion の応答に text がありません".to_owned())
    }
}

impl Drop for PhononServer {
    fn drop(&mut self) {
        let _ = self.child.kill();
        let _ = self.child.wait();
        let _ = fs::remove_file(pid_path());
    }
}

fn free_port() -> Result<u16, String> {
    let listener = TcpListener::bind("127.0.0.1:0")
        .map_err(|error| format!("空きポートを見つけられません: {error}"))?;
    listener
        .local_addr()
        .map(|address| address.port())
        .map_err(|error| format!("空きポートを読めません: {error}"))
}

fn random_key() -> String {
    let nanos = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|value| value.as_nanos())
        .unwrap_or_default();
    format!("pinest-{:x}-{:x}", std::process::id(), nanos)
}

fn tail(path: &Path, lines: usize) -> String {
    let Ok(text) = fs::read_to_string(path) else {
        return String::new();
    };
    let all: Vec<&str> = text.lines().collect();
    all[all.len().saturating_sub(lines)..].join("\n")
}
