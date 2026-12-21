//! Blocking WebSocket and HTTP workers.
//!
//! Rune owns the winit event loop and has no async executor. A dedicated
//! tungstenite thread reads JSON-RPC frames, a second thread runs ureq reads,
//! and both wake Rune through `Waker`. The UI thread drains `NetEvent`s in
//! `AppSpec::poll`, so token deltas coalesce into one commit per frame.

use std::io::Read;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::mpsc::{self, Receiver, Sender, TryRecvError};
use std::sync::{Arc, Mutex};
use std::thread::{self, JoinHandle};
use std::time::{Duration, Instant};

use serde_json::Value;
use tungstenite::stream::MaybeTlsStream;
use tungstenite::{ClientRequestBuilder, Message};

const PING_EVERY: Duration = Duration::from_secs(20);
const QUIET_LIMIT: Duration = Duration::from_secs(45);
const READ_TICK: Duration = Duration::from_millis(250);
const MAX_HTTP_BODY: usize = 64 * 1024 * 1024;

#[derive(Clone, Debug)]
pub enum NetCommand {
    Start { ws_url: String, token: String },
    Stop,
    Send(String),
}

#[derive(Clone, Debug)]
pub enum HttpCommand {
    Get { id: u64, url: String, token: String },
    Json {
        id: u64,
        method: String,
        url: String,
        token: String,
        body: Option<String>,
    },
}

#[derive(Debug)]
pub enum NetEvent {
    WsOpen,
    WsClosed {
        reason: String,
        auth_failed: bool,
    },
    WsMessage(Value),
    WsInvalid(String),
    Http {
        id: u64,
        status: u16,
        body: Result<Vec<u8>, String>,
    },
}

type Waker = rune::Waker;

pub struct NetHandle {
    ws_tx: Sender<NetCommand>,
    http_tx: Sender<HttpCommand>,
    events: Receiver<NetEvent>,
    waker: Arc<Mutex<Option<Waker>>>,
    shutdown: Arc<AtomicBool>,
    // Keeping the handles attached makes the workers live as long as this
    // handle; they are detached on quit instead of joined on the UI thread.
    #[allow(dead_code)]
    threads: Vec<JoinHandle<()>>,
}

impl NetHandle {
    pub fn new() -> NetHandle {
        let (ws_tx, ws_rx) = mpsc::channel();
        let (http_tx, http_rx) = mpsc::channel();
        let (event_tx, events) = mpsc::channel();
        let waker = Arc::new(Mutex::new(None));
        let shutdown = Arc::new(AtomicBool::new(false));

        let ws_events = event_tx.clone();
        let ws_waker = Arc::clone(&waker);
        let ws_shutdown = Arc::clone(&shutdown);
        let ws_thread = thread::Builder::new()
            .name("pinest-ws".to_owned())
            .spawn(move || ws_loop(ws_rx, ws_events, ws_waker, ws_shutdown))
            .expect("spawn websocket thread");

        let http_events = event_tx;
        let http_waker = Arc::clone(&waker);
        let http_shutdown = Arc::clone(&shutdown);
        let http_thread = thread::Builder::new()
            .name("pinest-http".to_owned())
            .spawn(move || http_loop(http_rx, http_events, http_waker, http_shutdown))
            .expect("spawn HTTP thread");

        NetHandle {
            ws_tx,
            http_tx,
            events,
            waker,
            shutdown,
            threads: vec![ws_thread, http_thread],
        }
    }

    pub fn set_waker(&self, waker: Waker) {
        if let Ok(mut slot) = self.waker.lock() {
            *slot = Some(waker);
        }
    }

    pub fn start(&self, ws_url: String, token: String) {
        let _ = self.ws_tx.send(NetCommand::Start { ws_url, token });
    }

    pub fn stop(&self) {
        let _ = self.ws_tx.send(NetCommand::Stop);
    }

    pub fn send_ws(&self, value: &Value) -> Result<(), String> {
        let text = serde_json::to_string(value).map_err(|error| error.to_string())?;
        self.ws_tx
            .send(NetCommand::Send(text))
            .map_err(|_| "The WebSocket worker has stopped".to_owned())
    }

    pub fn http_get(&self, id: u64, url: String, token: String) -> Result<(), String> {
        self.http_tx
            .send(HttpCommand::Get { id, url, token })
            .map_err(|_| "The HTTP worker has stopped".to_owned())
    }

    /// Sends one JSON request (PUT or DELETE) for the Hub management APIs
    /// that are not readable with GET.
    pub fn http_json(
        &self,
        id: u64,
        method: &str,
        url: String,
        token: String,
        body: Option<String>,
    ) -> Result<(), String> {
        self.http_tx
            .send(HttpCommand::Json {
                id,
                method: method.to_owned(),
                url,
                token,
                body,
            })
            .map_err(|_| "The HTTP worker has stopped".to_owned())
    }

    pub fn drain(&self) -> Vec<NetEvent> {
        let mut out = Vec::new();
        while let Ok(event) = self.events.try_recv() {
            out.push(event);
        }
        if !out.is_empty() {
            wake(&self.waker);
        }
        out
    }
}

impl Drop for NetHandle {
    fn drop(&mut self) {
        self.shutdown.store(true, Ordering::Relaxed);
        let _ = self.ws_tx.send(NetCommand::Stop);
    }
}

fn wake(waker: &Arc<Mutex<Option<Waker>>>) {
    if let Ok(slot) = waker.lock()
        && let Some(wake) = slot.as_ref()
    {
        wake();
    }
}

fn ws_loop(
    rx: Receiver<NetCommand>,
    events: Sender<NetEvent>,
    waker: Arc<Mutex<Option<Waker>>>,
    shutdown: Arc<AtomicBool>,
) {
    let mut config: Option<(String, String)> = None;
    let mut backoff = Duration::from_millis(500);

    loop {
        if shutdown.load(Ordering::Relaxed) {
            return;
        }
        let Some((ws_url, token)) = config.clone() else {
            match rx.recv_timeout(Duration::from_millis(200)) {
                Ok(NetCommand::Start { ws_url, token }) => {
                    config = Some((ws_url, token));
                    backoff = Duration::from_millis(500);
                }
                Ok(NetCommand::Stop) => return,
                Ok(NetCommand::Send(_)) | Err(mpsc::RecvTimeoutError::Timeout) => {}
                Err(mpsc::RecvTimeoutError::Disconnected) => return,
            }
            continue;
        };

        match connect_ws(&ws_url, &token) {
            Ok(mut socket) => {
                backoff = Duration::from_millis(500);
                let _ = events.send(NetEvent::WsOpen);
                wake(&waker);
                let mut last_rx = Instant::now();
                let mut last_ping = Instant::now();
                let mut restart = false;
                let mut stop = false;

                loop {
                    if shutdown.load(Ordering::Relaxed) {
                        stop = true;
                        break;
                    }
                    loop {
                        match rx.try_recv() {
                            Ok(NetCommand::Stop) => {
                                stop = true;
                                break;
                            }
                            Ok(NetCommand::Start { ws_url, token }) => {
                                config = Some((ws_url, token));
                                restart = true;
                                break;
                            }
                            Ok(NetCommand::Send(text)) => {
                                if let Err(error) = socket.send(Message::Text(text.into())) {
                                    let _ = events.send(NetEvent::WsClosed {
                                        reason: format!("send failed: {error}"),
                                        auth_failed: false,
                                    });
                                    wake(&waker);
                                    break;
                                }
                            }
                            Err(TryRecvError::Empty) => break,
                            Err(TryRecvError::Disconnected) => {
                                stop = true;
                                break;
                            }
                        }
                    }
                    if stop || restart {
                        break;
                    }

                    if last_rx.elapsed() > QUIET_LIMIT {
                        let _ = socket.close(None);
                        let _ = events.send(NetEvent::WsClosed {
                            reason: "no WebSocket traffic for 45 s".to_owned(),
                            auth_failed: false,
                        });
                        wake(&waker);
                        restart = true;
                        break;
                    }
                    if last_ping.elapsed() >= PING_EVERY {
                        last_ping = Instant::now();
                        if socket
                            .send(Message::Ping(tungstenite::Bytes::new()))
                            .is_err()
                        {
                            restart = true;
                            break;
                        }
                    }

                    match socket.read() {
                        Ok(Message::Text(text)) => {
                            last_rx = Instant::now();
                            match serde_json::from_str::<Value>(text.as_str()) {
                                Ok(value) => {
                                    let _ = events.send(NetEvent::WsMessage(value));
                                    wake(&waker);
                                }
                                Err(error) => {
                                    let _ = events.send(NetEvent::WsInvalid(format!(
                                        "invalid JSON from Hub: {error}"
                                    )));
                                    wake(&waker);
                                }
                            }
                        }
                        Ok(Message::Binary(bytes)) => {
                            last_rx = Instant::now();
                            let _ = events.send(NetEvent::WsInvalid(format!(
                                "unexpected binary WebSocket frame ({} bytes)",
                                bytes.len()
                            )));
                            wake(&waker);
                        }
                        Ok(Message::Ping(payload)) => {
                            last_rx = Instant::now();
                            let _ = socket.send(Message::Pong(payload));
                        }
                        Ok(Message::Pong(_)) => {
                            last_rx = Instant::now();
                        }
                        Ok(Message::Close(frame)) => {
                            let reason = frame
                                .map(|frame| frame.reason.to_string())
                                .unwrap_or_else(|| "closed by Hub".to_owned());
                            let _ = events.send(NetEvent::WsClosed {
                                reason,
                                auth_failed: false,
                            });
                            wake(&waker);
                            restart = true;
                            break;
                        }
                        Ok(Message::Frame(_)) => {}
                        Err(tungstenite::Error::Io(error))
                            if matches!(
                                error.kind(),
                                std::io::ErrorKind::WouldBlock | std::io::ErrorKind::TimedOut
                            ) => {}
                        Err(tungstenite::Error::ConnectionClosed)
                        | Err(tungstenite::Error::AlreadyClosed) => {
                            let _ = events.send(NetEvent::WsClosed {
                                reason: "connection closed".to_owned(),
                                auth_failed: false,
                            });
                            wake(&waker);
                            restart = true;
                            break;
                        }
                        Err(error) => {
                            let _ = events.send(NetEvent::WsClosed {
                                reason: format!("WebSocket error: {error}"),
                                auth_failed: false,
                            });
                            wake(&waker);
                            restart = true;
                            break;
                        }
                    }
                }

                let _ = socket.close(None);
                if stop || restart {
                    if stop {
                        return;
                    }
                    continue;
                }
            }
            Err(failure) => {
                let auth_failed = failure.auth_failed;
                let _ = events.send(NetEvent::WsClosed {
                    reason: format!("connect failed: {}", failure.message),
                    auth_failed,
                });
                wake(&waker);
                if auth_failed {
                    // Do not hammer a Hub that rejected the token. Wait for a
                    // new Start from the settings screen.
                    loop {
                        match rx.recv_timeout(Duration::from_millis(500)) {
                            Ok(NetCommand::Start { ws_url, token }) => {
                                config = Some((ws_url, token));
                                backoff = Duration::from_millis(500);
                                break;
                            }
                            Ok(NetCommand::Stop) => return,
                            Ok(NetCommand::Send(_)) | Err(mpsc::RecvTimeoutError::Timeout) => {
                                if shutdown.load(Ordering::Relaxed) {
                                    return;
                                }
                            }
                            Err(mpsc::RecvTimeoutError::Disconnected) => return,
                        }
                    }
                    continue;
                }
            }
        }

        // Reconnect with exponential backoff, but still react to Stop/Start.
        let deadline = Instant::now() + backoff;
        backoff = (backoff * 2).min(Duration::from_secs(30));
        loop {
            if shutdown.load(Ordering::Relaxed) {
                return;
            }
            let remaining = deadline.saturating_duration_since(Instant::now());
            if remaining.is_zero() {
                break;
            }
            match rx.recv_timeout(remaining.min(Duration::from_millis(200))) {
                Ok(NetCommand::Stop) => return,
                Ok(NetCommand::Start { ws_url, token }) => {
                    config = Some((ws_url, token));
                    backoff = Duration::from_millis(500);
                    break;
                }
                Ok(NetCommand::Send(_)) | Err(mpsc::RecvTimeoutError::Timeout) => {}
                Err(mpsc::RecvTimeoutError::Disconnected) => return,
            }
        }
    }
}

struct ConnectFailure {
    message: String,
    auth_failed: bool,
}

fn connect_ws(
    ws_url: &str,
    token: &str,
) -> Result<tungstenite::WebSocket<MaybeTlsStream<std::net::TcpStream>>, ConnectFailure> {
    let uri: tungstenite::http::Uri = ws_url.parse().map_err(|error| ConnectFailure {
        message: format!("invalid WebSocket URL: {error}"),
        auth_failed: false,
    })?;
    let builder =
        ClientRequestBuilder::new(uri).with_header("Authorization", format!("Bearer {token}"));
    let (mut socket, _response) =
        tungstenite::connect(builder).map_err(|error| ConnectFailure {
            auth_failed: is_auth_error(&error),
            message: error.to_string(),
        })?;
    set_read_timeout(&mut socket, READ_TICK);
    Ok(socket)
}

fn set_read_timeout(
    socket: &mut tungstenite::WebSocket<MaybeTlsStream<std::net::TcpStream>>,
    duration: Duration,
) {
    match socket.get_mut() {
        MaybeTlsStream::Plain(stream) => {
            let _ = stream.set_read_timeout(Some(duration));
            let _ = stream.set_nodelay(true);
        }
        MaybeTlsStream::NativeTls(stream) => {
            let _ = stream.get_ref().set_read_timeout(Some(duration));
            let _ = stream.get_ref().set_nodelay(true);
        }
        _ => {}
    }
}

fn is_auth_error(error: &tungstenite::Error) -> bool {
    match error {
        tungstenite::Error::Http(response) => {
            matches!(response.status().as_u16(), 401 | 403)
        }
        _ => false,
    }
}

fn http_loop(
    rx: Receiver<HttpCommand>,
    events: Sender<NetEvent>,
    waker: Arc<Mutex<Option<Waker>>>,
    shutdown: Arc<AtomicBool>,
) {
    let agent = match build_agent() {
        Ok(agent) => agent,
        Err(error) => {
            eprintln!("[pinest] HTTP worker disabled: {error}");
            return;
        }
    };

    loop {
        if shutdown.load(Ordering::Relaxed) {
            return;
        }
        match rx.recv_timeout(Duration::from_millis(250)) {
            Ok(HttpCommand::Get { id, url, token }) => {
                let result = fetch(&agent, &url, &token);
                let (status, body) = match result {
                    Ok((status, body)) => (status, Ok(body)),
                    Err(error) => (0, Err(error)),
                };
                let _ = events.send(NetEvent::Http { id, status, body });
                wake(&waker);
            }
            Ok(HttpCommand::Json {
                id,
                method,
                url,
                token,
                body,
            }) => {
                let result = fetch_json(&agent, &method, &url, &token, body.as_deref());
                let (status, body) = match result {
                    Ok((status, body)) => (status, Ok(body)),
                    Err(error) => (0, Err(error)),
                };
                let _ = events.send(NetEvent::Http { id, status, body });
                wake(&waker);
            }
            Err(mpsc::RecvTimeoutError::Timeout) => {}
            Err(mpsc::RecvTimeoutError::Disconnected) => return,
        }
    }
}

fn build_agent() -> Result<ureq::Agent, String> {
    let tls = ureq::tls::TlsConfig::builder()
        .provider(ureq::tls::TlsProvider::NativeTls)
        .build();
    let config = ureq::Agent::config_builder()
        .timeout_global(Some(Duration::from_secs(60)))
        .http_status_as_error(false)
        .tls_config(tls)
        .build();
    Ok(config.into())
}

fn fetch(agent: &ureq::Agent, url: &str, token: &str) -> Result<(u16, Vec<u8>), String> {
    let mut response = agent
        .get(url)
        .header("Authorization", &format!("Bearer {token}"))
        .header("Accept", "application/json")
        .call()
        .map_err(|error| format!("GET {url} failed: {error}"))?;
    let status = response.status().as_u16();
    let mut body = Vec::new();
    response
        .body_mut()
        .as_reader()
        .take(MAX_HTTP_BODY as u64)
        .read_to_end(&mut body)
        .map_err(|error| format!("reading {url} failed: {error}"))?;
    Ok((status, body))
}

fn fetch_json(
    agent: &ureq::Agent,
    method: &str,
    url: &str,
    token: &str,
    body: Option<&str>,
) -> Result<(u16, Vec<u8>), String> {
    let authorization = format!("Bearer {token}");
    let mut response = match method {
        "PUT" => agent
            .put(url)
            .header("Authorization", &authorization)
            .header("Accept", "application/json")
            .header("Content-Type", "application/json")
            .send(body.unwrap_or("{}"))
            .map_err(|error| format!("PUT {url} failed: {error}"))?,
        "DELETE" => agent
            .delete(url)
            .header("Authorization", &authorization)
            .header("Accept", "application/json")
            .call()
            .map_err(|error| format!("DELETE {url} failed: {error}"))?,
        other => return Err(format!("unsupported HTTP method {other}")),
    };
    let status = response.status().as_u16();
    let mut bytes = Vec::new();
    response
        .body_mut()
        .as_reader()
        .take(MAX_HTTP_BODY as u64)
        .read_to_end(&mut bytes)
        .map_err(|error| format!("reading {url} failed: {error}"))?;
    Ok((status, bytes))
}
