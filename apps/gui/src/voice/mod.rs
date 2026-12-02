//! Voice input for the composer.
//!
//! One long-lived worker owns the microphone, the loaded local model and the
//! Phonon server. The UI sends commands and drains events; it never waits for
//! a device, a download or a decode. That also means a model loads once: the
//! first sentence pays for it, the next ones do not.
//!
//! Backends are chosen in settings: four GGUF models through the pinned
//! transcribe.cpp runtime, Phonon-2.5 through Fermion's MLX command on Apple
//! silicon, or one OpenAI-compatible cloud endpoint.

mod capture;
mod cloud;
mod download;
mod phonon;
mod transcribe;
mod wav;

use std::collections::HashMap;
use std::sync::atomic::{AtomicU32, Ordering};
use std::sync::mpsc::{self, Receiver, Sender};
use std::sync::{Arc, Mutex};
use std::time::{Duration, Instant};

use rune::Waker;

use crate::config::VoiceEngine;
pub(crate) use crate::config::voice_dir;

const MAX_RECORDING: Duration = Duration::from_secs(300);
const MIN_SAMPLES: usize = 1_600; // 0.1 s at 16 kHz

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum LocalKind {
    Transcribe,
    Phonon,
}

#[derive(Clone, Copy, Debug)]
pub struct LocalModel {
    pub id: &'static str,
    pub name: &'static str,
    pub kind: LocalKind,
    pub size: u64,
    pub note: &'static str,
    pub repo: Option<&'static str>,
    pub file: Option<&'static str>,
    pub sha256: Option<&'static str>,
}

impl LocalModel {
    pub fn url(&self) -> Option<String> {
        Some(format!(
            "https://huggingface.co/{}/resolve/main/{}",
            self.repo?, self.file?
        ))
    }
}

pub const LOCAL_MODELS: &[LocalModel] = &[
    LocalModel {
        id: "whisper-large-v3-turbo",
        name: "Whisper large-v3-turbo",
        kind: LocalKind::Transcribe,
        size: 619_628_096,
        note: "日本語を含む多言語 · Whisper · Q5_K_M",
        repo: Some("handy-computer/whisper-large-v3-turbo-gguf"),
        file: Some("whisper-large-v3-turbo-Q5_K_M.gguf"),
        sha256: Some("06fc9923c09fb3ae878ea12c34d1be3ed18fad039ab14b4b045c7b6c40af56b2"),
    },
    LocalModel {
        id: "whisper-small",
        name: "Whisper small",
        kind: LocalKind::Transcribe,
        size: 269_751_136,
        note: "日本語を含む多言語 · Whisper · 小型・高速 · Q8_0",
        repo: Some("handy-computer/whisper-small-gguf"),
        file: Some("whisper-small-Q8_0.gguf"),
        sha256: Some("9b9c8811bbcc82a7766f0fb0925614bdacb0923b2cc630daeac17108b655b860"),
    },
    LocalModel {
        id: "parakeet-tdt-0.6b-v3",
        name: "Parakeet TDT 0.6B v3",
        kind: LocalKind::Transcribe,
        size: 739_508_576,
        note: "英語と欧州25言語 · 日本語なし · Q8_0",
        repo: Some("handy-computer/parakeet-tdt-0.6b-v3-gguf"),
        file: Some("parakeet-tdt-0.6b-v3-Q8_0.gguf"),
        sha256: Some("5859f77944efcd8eafa23a6350731960b2b55b2203df51f319665c807d802cc7"),
    },
    LocalModel {
        id: "qwen3-asr-0.6b",
        name: "Qwen3-ASR 0.6B",
        kind: LocalKind::Transcribe,
        size: 850_423_456,
        note: "日本語を含む多言語 · 高速 · Q8_0",
        repo: Some("handy-computer/Qwen3-ASR-0.6B-gguf"),
        file: Some("Qwen3-ASR-0.6B-Q8_0.gguf"),
        sha256: Some("f081b2d5e23bd669d92cc331d722a8a0681943b8e6f34b48996fd5c319b5acd8"),
    },
    LocalModel {
        id: "phonon-2.5",
        name: "Phonon 2.5",
        kind: LocalKind::Phonon,
        size: 156 * 1024 * 1024,
        note: "英語と欧州25言語 · 日本語なし · macOS (Apple Silicon) のみ",
        repo: None,
        file: None,
        sha256: None,
    },
];

pub fn model(id: &str) -> Option<&'static LocalModel> {
    LOCAL_MODELS.iter().find(|model| model.id == id)
}

pub fn available(model: &LocalModel) -> bool {
    match model.kind {
        LocalKind::Transcribe => cfg!(any(target_os = "windows", target_os = "macos")),
        LocalKind::Phonon => phonon::supported(),
    }
}

pub fn installed(model: &LocalModel) -> bool {
    match model.kind {
        LocalKind::Transcribe => transcribe::model_path(model).is_file(),
        LocalKind::Phonon => phonon::model_installed() && phonon::runtime_installed(),
    }
}

/// Whether a request can start now, without downloading or asking the OS
/// for anything. The composer uses this to send a person to the right
/// settings page instead of failing after they have spoken.
pub fn ready(request: &VoiceRequest) -> Result<(), String> {
    match request.engine {
        VoiceEngine::Cloud => {
            if request.cloud_url.trim().is_empty() {
                return Err("クラウドの Base URL が空です".to_owned());
            }
            match url::Url::parse(request.cloud_url.trim()) {
                Ok(url) if matches!(url.scheme(), "http" | "https") => {}
                Ok(_) => {
                    return Err(
                        "クラウドの Base URL は http または https で指定してください".to_owned(),
                    );
                }
                Err(error) => return Err(format!("クラウドの Base URL が不正です: {error}")),
            }
            if request.cloud_model.trim().is_empty() {
                return Err("クラウドのモデル名が空です".to_owned());
            }
            if request.cloud_key.trim().is_empty() {
                return Err("クラウドの API キーが未設定です".to_owned());
            }
            Ok(())
        }
        VoiceEngine::Local => {
            let model = model(&request.local_model)
                .ok_or_else(|| format!("{} は音声モデルではありません", request.local_model))?;
            if !available(model) {
                return Err(format!("{} はこの環境では使えません", model.name));
            }
            if !installed(model) {
                return Err(format!(
                    "{} はまだダウンロードされていません。設定の「音声入力」から準備してください",
                    model.name
                ));
            }
            if model.kind == LocalKind::Transcribe && !transcribe::runtime_installed() {
                return Err(
                    "ローカル音声ランタイムがまだ導入されていません。設定の「音声入力」から準備してください"
                        .to_owned(),
                );
            }
            Ok(())
        }
    }
}

pub fn runtime_installed() -> bool {
    transcribe::runtime_installed()
}

pub fn runtime_size() -> u64 {
    transcribe::runtime_size()
}

pub fn size_text(size: u64) -> String {
    if size >= 1024 * 1024 * 1024 {
        format!("{:.1} GB", size as f64 / (1024.0 * 1024.0 * 1024.0))
    } else {
        format!("{:.0} MB", size as f64 / (1024.0 * 1024.0))
    }
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Status {
    #[default]
    Idle,
    Recording,
    Transcribing,
    Preparing,
}

impl Status {
    pub fn busy(self) -> bool {
        self != Status::Idle
    }
}

#[derive(Clone, Copy, Debug, Default)]
pub struct DownloadProgress {
    pub received: u64,
    pub total: Option<u64>,
}

#[derive(Debug, Default)]
pub struct VoiceUi {
    pub status: Status,
    pub started: f64,
    pub error: Option<String>,
    pub notice: Option<String>,
    pub downloads: HashMap<String, DownloadProgress>,
    pub setup: HashMap<String, String>,
    pub elapsed: f64,
}

impl VoiceUi {
    pub fn progress(&self, key: &str) -> Option<f32> {
        let progress = self.downloads.get(key)?;
        progress
            .total
            .filter(|total| *total > 0)
            .map(|total| progress.received as f32 / total as f32)
    }

    pub fn reset(&mut self) {
        *self = VoiceUi::default();
    }
}

#[derive(Clone, Debug)]
pub struct Transcript {
    pub text: String,
    pub truncated: bool,
}

#[derive(Clone)]
pub struct VoiceRequest {
    pub engine: VoiceEngine,
    pub local_model: String,
    pub language: Option<String>,
    pub cloud_url: String,
    pub cloud_model: String,
    pub cloud_key: String,
}

enum Command {
    Start(VoiceRequest),
    Stop,
    Cancel,
    Prepare(VoiceRequest),
    Remove(String),
    Shutdown,
}

pub enum VoiceEvent {
    Status(Status),
    Transcript(String),
    Error(String),
    Notice(String),
    Download {
        key: String,
        received: u64,
        total: Option<u64>,
    },
    DownloadDone(String),
    DownloadError {
        key: String,
        message: String,
    },
    SetupLine {
        key: String,
        line: String,
    },
    SetupDone(String),
    Prepared(String),
    Removed(String),
}

pub struct VoiceHandle {
    tx: Sender<Command>,
    commands: Option<Receiver<Command>>,
    event_tx: Sender<VoiceEvent>,
    events: Receiver<VoiceEvent>,
    waker: Arc<Mutex<Option<Waker>>>,
    level: Arc<AtomicU32>,
    worker: Option<std::thread::JoinHandle<()>>,
}

impl VoiceHandle {
    pub fn new() -> VoiceHandle {
        let (tx, commands) = mpsc::channel();
        let (event_tx, events) = mpsc::channel();
        VoiceHandle {
            tx,
            commands: Some(commands),
            event_tx,
            events,
            waker: Arc::new(Mutex::new(None)),
            level: Arc::new(AtomicU32::new(0.0f32.to_bits())),
            worker: None,
        }
    }

    pub fn set_waker(&self, waker: Waker) {
        if let Ok(mut slot) = self.waker.lock() {
            *slot = Some(waker);
        }
    }

    /// Start the worker once. Verification runs never do: a scene never opens
    /// a microphone or a network connection.
    pub fn start_worker(&mut self) {
        if self.worker.is_some() {
            return;
        }
        let Some(commands) = self.commands.take() else {
            return;
        };
        // A crash can leave the MLX server behind; the single-instance guard
        // means a PID file here belongs to this app, not another copy.
        phonon::kill_running();
        let events = self.event_tx.clone();
        let waker = Arc::clone(&self.waker);
        let level = Arc::clone(&self.level);
        match std::thread::Builder::new()
            .name("pinest-voice".to_owned())
            .spawn(move || worker(commands, events, waker, level))
        {
            Ok(worker) => self.worker = Some(worker),
            Err(error) => eprintln!("pinest-gui: voice worker unavailable: {error}"),
        }
    }

    pub fn start_recording(&self, request: VoiceRequest) -> Result<(), String> {
        self.send(Command::Start(request))
    }

    pub fn stop_recording(&self) -> Result<(), String> {
        self.send(Command::Stop)
    }

    pub fn cancel_recording(&self) -> Result<(), String> {
        self.send(Command::Cancel)
    }

    pub fn prepare(&self, request: VoiceRequest) -> Result<(), String> {
        self.send(Command::Prepare(request))
    }

    pub fn remove(&self, model: String) -> Result<(), String> {
        self.send(Command::Remove(model))
    }

    pub fn shutdown(&mut self) {
        let _ = self.tx.send(Command::Shutdown);
        phonon::kill_running();
        self.worker.take();
    }

    pub fn drain(&self) -> Vec<VoiceEvent> {
        let mut out = Vec::new();
        while let Ok(event) = self.events.try_recv() {
            out.push(event);
        }
        out
    }

    pub fn level(&self) -> f32 {
        let value = f32::from_bits(self.level.load(Ordering::Relaxed));
        if value.is_finite() {
            value.clamp(0.0, 1.0)
        } else {
            0.0
        }
    }

    fn send(&self, command: Command) -> Result<(), String> {
        self.tx
            .send(command)
            .map_err(|_| "音声入力ワーカーが停止しています".to_owned())
    }
}

impl Drop for VoiceHandle {
    fn drop(&mut self) {
        let _ = self.tx.send(Command::Shutdown);
        phonon::kill_running();
    }
}

fn worker(
    commands: Receiver<Command>,
    events: Sender<VoiceEvent>,
    waker: Arc<Mutex<Option<Waker>>>,
    level: Arc<AtomicU32>,
) {
    let mut engine: Option<transcribe::LocalEngine> = None;
    let mut loaded: Option<String> = None;
    let mut server: Option<phonon::PhononServer> = None;
    while let Ok(command) = commands.recv() {
        match command {
            Command::Shutdown => break,
            Command::Start(request) => {
                let capture = match capture::Capture::start(Arc::clone(&level)) {
                    Ok(capture) => capture,
                    Err(error) => {
                        send_error(&events, &waker, error);
                        send_status(&events, &waker, Status::Idle);
                        continue;
                    }
                };
                send_status(&events, &waker, Status::Recording);
                match record_until_stopped(&commands, &events, &waker, capture) {
                    Recorded::Samples(samples) => {
                        send_status(&events, &waker, Status::Transcribing);
                        match transcribe_request(
                            &request,
                            &samples,
                            &mut engine,
                            &mut loaded,
                            &mut server,
                            &events,
                            &waker,
                        ) {
                            Ok(transcript) => {
                                if transcript.truncated {
                                    send_event(
                                        &events,
                                        &waker,
                                        VoiceEvent::Notice(
                                            "音声が長く、一部だけ認識されました".to_owned(),
                                        ),
                                    );
                                }
                                if transcript.text.trim().is_empty() {
                                    send_event(
                                        &events,
                                        &waker,
                                        VoiceEvent::Notice("認識結果が空でした".to_owned()),
                                    );
                                } else {
                                    send_event(
                                        &events,
                                        &waker,
                                        VoiceEvent::Transcript(transcript.text),
                                    );
                                }
                            }
                            Err(error) => send_error(&events, &waker, error),
                        }
                        send_status(&events, &waker, Status::Idle);
                    }
                    Recorded::Cancelled => {
                        send_status(&events, &waker, Status::Idle);
                    }
                    Recorded::Shutdown => break,
                }
            }
            Command::Prepare(request) => {
                send_status(&events, &waker, Status::Preparing);
                match prepare_request(
                    &request,
                    &mut engine,
                    &mut loaded,
                    &mut server,
                    &events,
                    &waker,
                ) {
                    Ok(()) => {
                        send_event(
                            &events,
                            &waker,
                            VoiceEvent::Prepared(request.local_model.clone()),
                        );
                    }
                    Err(message) => {
                        send_event(
                            &events,
                            &waker,
                            VoiceEvent::DownloadError {
                                key: request.local_model.clone(),
                                message: message.clone(),
                            },
                        );
                        send_error(&events, &waker, message);
                    }
                }
                send_status(&events, &waker, Status::Idle);
            }
            Command::Remove(id) => {
                let result = match model(&id) {
                    Some(model) if model.kind == LocalKind::Transcribe => {
                        if loaded.as_deref() == Some(id.as_str()) {
                            engine = None;
                            loaded = None;
                        }
                        let path = transcribe::model_path(model);
                        if path.exists() {
                            std::fs::remove_file(&path)
                                .map_err(|error| format!("{}: {error}", path.display()))
                        } else {
                            Ok(())
                        }
                    }
                    Some(model) if model.kind == LocalKind::Phonon => {
                        server = None;
                        phonon::remove_model()
                    }
                    _ => Err(format!("{id} は音声モデルではありません")),
                };
                match result {
                    Ok(()) => send_event(&events, &waker, VoiceEvent::Removed(id)),
                    Err(message) => send_event(
                        &events,
                        &waker,
                        VoiceEvent::DownloadError {
                            key: id,
                            message: message.clone(),
                        },
                    ),
                }
            }
            Command::Stop | Command::Cancel => {}
        }
    }
    drop(server);
}

enum Recorded {
    Samples(Vec<f32>),
    Cancelled,
    Shutdown,
}

fn record_until_stopped(
    commands: &Receiver<Command>,
    events: &Sender<VoiceEvent>,
    waker: &Arc<Mutex<Option<Waker>>>,
    capture: capture::Capture,
) -> Recorded {
    let start = Instant::now();
    loop {
        if start.elapsed() >= MAX_RECORDING {
            break;
        }
        match commands.recv_timeout(Duration::from_millis(50)) {
            Ok(Command::Stop) => break,
            Ok(Command::Cancel) => {
                capture.cancel();
                return Recorded::Cancelled;
            }
            Ok(Command::Shutdown) => {
                capture.cancel();
                return Recorded::Shutdown;
            }
            Ok(_) => {}
            Err(mpsc::RecvTimeoutError::Timeout) => {}
            Err(mpsc::RecvTimeoutError::Disconnected) => {
                capture.cancel();
                return Recorded::Shutdown;
            }
        }
    }
    match capture.stop() {
        Ok(samples) if samples.len() >= MIN_SAMPLES => Recorded::Samples(samples),
        Ok(_) => {
            send_error(events, waker, "録音が短すぎます".to_owned());
            Recorded::Cancelled
        }
        Err(error) => {
            send_error(events, waker, error);
            Recorded::Cancelled
        }
    }
}

fn transcribe_request(
    request: &VoiceRequest,
    samples: &[f32],
    engine: &mut Option<transcribe::LocalEngine>,
    loaded: &mut Option<String>,
    server: &mut Option<phonon::PhononServer>,
    events: &Sender<VoiceEvent>,
    waker: &Arc<Mutex<Option<Waker>>>,
) -> Result<Transcript, String> {
    match request.engine {
        VoiceEngine::Cloud => cloud::transcribe(
            &request.cloud_url,
            &request.cloud_model,
            &request.cloud_key,
            request.language.as_deref(),
            samples,
        )
        .map(|text| Transcript {
            text,
            truncated: false,
        }),
        VoiceEngine::Local => {
            let selected = model(&request.local_model)
                .ok_or_else(|| format!("{} は音声モデルではありません", request.local_model))?;
            if !available(selected) {
                return Err(format!("{} はこの環境では使えません", selected.name));
            }
            match selected.kind {
                LocalKind::Transcribe => {
                    prepare_transcribe(selected, engine, loaded, events, waker)?;
                    send_event(events, waker, VoiceEvent::SetupDone(selected.id.to_owned()));
                    let engine = engine
                        .as_mut()
                        .ok_or_else(|| "ローカル音声エンジンがありません".to_owned())?;
                    engine.transcribe(samples, request.language.as_deref())
                }
                LocalKind::Phonon => {
                    prepare_phonon(selected, server, events, waker)?;
                    send_event(events, waker, VoiceEvent::SetupDone(selected.id.to_owned()));
                    let server = server
                        .as_mut()
                        .ok_or_else(|| "Phonon サーバーがありません".to_owned())?;
                    server
                        .transcribe(samples, request.language.as_deref())
                        .map(|text| Transcript {
                            text,
                            truncated: false,
                        })
                }
            }
        }
    }
}

fn prepare_request(
    request: &VoiceRequest,
    engine: &mut Option<transcribe::LocalEngine>,
    loaded: &mut Option<String>,
    server: &mut Option<phonon::PhononServer>,
    events: &Sender<VoiceEvent>,
    waker: &Arc<Mutex<Option<Waker>>>,
) -> Result<(), String> {
    match request.engine {
        VoiceEngine::Cloud => {
            if request.cloud_url.trim().is_empty() {
                return Err("クラウドの Base URL が空です".to_owned());
            }
            match url::Url::parse(request.cloud_url.trim()) {
                Ok(url) if matches!(url.scheme(), "http" | "https") => {}
                Ok(_) => {
                    return Err(
                        "クラウドの Base URL は http または https で指定してください".to_owned(),
                    );
                }
                Err(error) => return Err(format!("クラウドの Base URL が不正です: {error}")),
            }
            if request.cloud_model.trim().is_empty() {
                return Err("クラウドのモデル名が空です".to_owned());
            }
            if request.cloud_key.trim().is_empty() {
                return Err("クラウドの API キーが未設定です".to_owned());
            }
            Ok(())
        }
        VoiceEngine::Local => {
            let selected = model(&request.local_model)
                .ok_or_else(|| format!("{} は音声モデルではありません", request.local_model))?;
            if !available(selected) {
                return Err(format!("{} はこの環境では使えません", selected.name));
            }
            match selected.kind {
                LocalKind::Transcribe => {
                    prepare_transcribe(selected, engine, loaded, events, waker)
                }
                LocalKind::Phonon => prepare_phonon(selected, server, events, waker),
            }
        }
    }
}

fn prepare_transcribe(
    selected: &'static LocalModel,
    engine: &mut Option<transcribe::LocalEngine>,
    loaded: &mut Option<String>,
    events: &Sender<VoiceEvent>,
    waker: &Arc<Mutex<Option<Waker>>>,
) -> Result<(), String> {
    if !transcribe::runtime_installed() {
        let key = "transcribe-runtime";
        let mut progress = |received, total| {
            send_event(
                events,
                waker,
                VoiceEvent::Download {
                    key: key.to_owned(),
                    received,
                    total,
                },
            );
        };
        if let Err(message) = transcribe::ensure_runtime(&mut progress) {
            send_event(
                events,
                waker,
                VoiceEvent::DownloadError {
                    key: key.to_owned(),
                    message: message.clone(),
                },
            );
            return Err(message);
        }
        send_event(events, waker, VoiceEvent::DownloadDone(key.to_owned()));
    }
    if !installed(selected) {
        let key = selected.id.to_owned();
        let mut progress = |received, total| {
            send_event(
                events,
                waker,
                VoiceEvent::Download {
                    key: key.clone(),
                    received,
                    total,
                },
            );
        };
        if let Err(message) = transcribe::ensure_model(selected, &mut progress) {
            send_event(
                events,
                waker,
                VoiceEvent::DownloadError {
                    key: selected.id.to_owned(),
                    message: message.clone(),
                },
            );
            return Err(message);
        }
        send_event(
            events,
            waker,
            VoiceEvent::DownloadDone(selected.id.to_owned()),
        );
    }
    if loaded.as_deref() != Some(selected.id) {
        send_event(
            events,
            waker,
            VoiceEvent::SetupLine {
                key: selected.id.to_owned(),
                line: "モデルを読み込んでいます…".to_owned(),
            },
        );
        *engine = None;
        *loaded = None;
        let path = transcribe::model_path(selected);
        *engine = Some(transcribe::LocalEngine::load(&path)?);
        *loaded = Some(selected.id.to_owned());
    }
    Ok(())
}

fn prepare_phonon(
    selected: &'static LocalModel,
    server: &mut Option<phonon::PhononServer>,
    events: &Sender<VoiceEvent>,
    waker: &Arc<Mutex<Option<Waker>>>,
) -> Result<(), String> {
    if !installed(selected) {
        let key = selected.id.to_owned();
        let mut line = |text: &str| {
            send_event(
                events,
                waker,
                VoiceEvent::SetupLine {
                    key: key.clone(),
                    line: text.to_owned(),
                },
            );
        };
        if let Err(message) = phonon::ensure_model(&mut line) {
            send_event(
                events,
                waker,
                VoiceEvent::DownloadError {
                    key: selected.id.to_owned(),
                    message: message.clone(),
                },
            );
            return Err(message);
        }
        send_event(
            events,
            waker,
            VoiceEvent::DownloadDone(selected.id.to_owned()),
        );
    }
    if server.as_mut().is_some_and(|server| !server.is_alive()) {
        *server = None;
    }
    if server.is_none() {
        let key = selected.id.to_owned();
        let mut line = |text: &str| {
            send_event(
                events,
                waker,
                VoiceEvent::SetupLine {
                    key: key.clone(),
                    line: text.to_owned(),
                },
            );
        };
        *server = Some(phonon::PhononServer::start(&mut line)?);
    }
    Ok(())
}

fn send_status(events: &Sender<VoiceEvent>, waker: &Arc<Mutex<Option<Waker>>>, status: Status) {
    send_event(events, waker, VoiceEvent::Status(status));
}

fn send_error(events: &Sender<VoiceEvent>, waker: &Arc<Mutex<Option<Waker>>>, message: String) {
    send_event(events, waker, VoiceEvent::Error(message));
}

fn send_event(events: &Sender<VoiceEvent>, waker: &Arc<Mutex<Option<Waker>>>, event: VoiceEvent) {
    if events.send(event).is_ok()
        && let Ok(slot) = waker.lock()
        && let Some(wake) = slot.as_ref()
    {
        wake();
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_catalog_has_one_entry_per_id_and_a_usable_default() {
        let mut seen = std::collections::HashSet::new();
        for model in LOCAL_MODELS {
            assert!(seen.insert(model.id), "duplicate {}", model.id);
            if model.kind == LocalKind::Transcribe {
                assert!(model.url().is_some(), "{} has no url", model.id);
                assert!(model.sha256.is_some(), "{} has no sha", model.id);
                assert!(model.file.is_some(), "{} has no file", model.id);
            }
        }
        assert!(model("whisper-large-v3-turbo").is_some());
    }

    #[test]
    fn a_cloud_request_needs_a_usable_url_model_and_key() {
        let request = VoiceRequest {
            engine: VoiceEngine::Cloud,
            local_model: "whisper-large-v3-turbo".to_owned(),
            language: None,
            cloud_url: "https://api.openai.com/v1".to_owned(),
            cloud_model: "gpt-4o-mini-transcribe".to_owned(),
            cloud_key: "key".to_owned(),
        };
        assert!(ready(&request).is_ok());
        let mut broken = request.clone();
        broken.cloud_url = "not a url".to_owned();
        assert!(ready(&broken).is_err());
        let mut broken = request.clone();
        broken.cloud_url = "file:///tmp/socket".to_owned();
        assert!(ready(&broken).is_err());
        let mut broken = request;
        broken.cloud_key.clear();
        assert!(ready(&broken).is_err());
    }

    #[test]
    fn phonon_is_available_exactly_on_apple_silicon() {
        let phonon = model("phonon-2.5").expect("phonon");
        assert_eq!(
            available(phonon),
            cfg!(all(target_os = "macos", target_arch = "aarch64"))
        );
        assert!(available(model("whisper-large-v3-turbo").expect("whisper")));
    }
}
