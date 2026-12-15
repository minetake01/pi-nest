//! Streaming downloads with a pinned SHA-256.
//!
//! Both the local runtime archive and the GGUF models are large, so the bytes
//! go straight to a `.part` file while the hash is computed. A file appears at
//! its final name only after the hash matches; a failed or interrupted fetch
//! leaves nothing a later run could mistake for a model.

use std::fs::{self, File};
use std::io::{Read, Write};
use std::path::Path;
use std::time::{Duration, Instant};

use sha2::{Digest, Sha256};

const CHUNK: usize = 64 * 1024;
const PROGRESS_EVERY: Duration = Duration::from_millis(150);

/// Download `url` to `dest`, verifying `sha256` before the rename.
///
/// `on_progress` receives bytes received and the reported total; it is called
/// at most every 150 ms and once at the end. `dest` existing is not treated as
/// success here: callers that want that use [`fetch_if_missing`].
pub fn fetch(
    url: &str,
    dest: &Path,
    sha256: &str,
    on_progress: &mut dyn FnMut(u64, Option<u64>),
) -> Result<(), String> {
    let Some(parent) = dest.parent() else {
        return Err(format!("保存先が不正です: {}", dest.display()));
    };
    fs::create_dir_all(parent).map_err(|error| format!("{}: {error}", parent.display()))?;
    let part = dest.with_extension(format!(
        "{}.part",
        dest.extension()
            .and_then(|extension| extension.to_str())
            .unwrap_or("bin")
    ));

    let tls = ureq::tls::TlsConfig::builder()
        .provider(ureq::tls::TlsProvider::NativeTls)
        .build();
    let config = ureq::Agent::config_builder()
        .timeout_global(None)
        .http_status_as_error(false)
        .tls_config(tls)
        .build();
    let agent: ureq::Agent = config.into();

    let mut response = agent
        .get(url)
        .header("Accept-Encoding", "identity")
        .call()
        .map_err(|error| format!("GET {url} failed: {error}"))?;
    let status = response.status().as_u16();
    if !(200..300).contains(&status) {
        let mut body = String::new();
        let _ = response
            .body_mut()
            .as_reader()
            .take(2048)
            .read_to_string(&mut body);
        return Err(format!(
            "GET {url} returned HTTP {status}: {}",
            body.trim().chars().take(500).collect::<String>()
        ));
    }
    let total = response
        .headers()
        .get("content-length")
        .and_then(|value| value.to_str().ok())
        .and_then(|value| value.parse::<u64>().ok());

    let mut file = File::create(&part).map_err(|error| format!("{}: {error}", part.display()))?;
    let mut reader = response.body_mut().as_reader();
    let mut hasher = Sha256::new();
    let mut buffer = [0u8; CHUNK];
    let mut received = 0u64;
    let mut last = Instant::now();
    on_progress(0, total);
    loop {
        let read = reader
            .read(&mut buffer)
            .map_err(|error| format!("reading {url} failed: {error}"))?;
        if read == 0 {
            break;
        }
        file.write_all(&buffer[..read])
            .map_err(|error| format!("{}: {error}", part.display()))?;
        hasher.update(&buffer[..read]);
        received += read as u64;
        if last.elapsed() >= PROGRESS_EVERY {
            on_progress(received, total);
            last = Instant::now();
        }
    }
    file.sync_all()
        .map_err(|error| format!("{}: {error}", part.display()))?;
    drop(file);
    on_progress(received, total);

    let actual = hex(hasher.finalize().as_slice());
    if !actual.eq_ignore_ascii_case(sha256) {
        let _ = fs::remove_file(&part);
        return Err(format!(
            "ダウンロードしたファイルの SHA-256 が一致しません（期待 {sha256}, 実際 {actual}）"
        ));
    }
    if dest.exists() {
        fs::remove_file(dest).map_err(|error| format!("{}: {error}", dest.display()))?;
    }
    fs::rename(&part, dest).map_err(|error| format!("{}: {error}", dest.display()))
}

/// Fetch only when `dest` is absent. A file that is already there is assumed
/// to be the verified one this function would have written.
pub fn fetch_if_missing(
    url: &str,
    dest: &Path,
    sha256: &str,
    on_progress: &mut dyn FnMut(u64, Option<u64>),
) -> Result<(), String> {
    if dest.is_file() {
        on_progress(0, None);
        return Ok(());
    }
    fetch(url, dest, sha256, on_progress)
}

pub fn hex(bytes: &[u8]) -> String {
    let mut out = String::with_capacity(bytes.len() * 2);
    for byte in bytes {
        out.push_str(&format!("{byte:02x}"));
    }
    out
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::{Read, Write};
    use std::net::TcpListener;
    use std::thread;

    fn serve(body: &'static [u8]) -> (u16, thread::JoinHandle<()>) {
        let listener = TcpListener::bind("127.0.0.1:0").expect("listener");
        let port = listener.local_addr().expect("address").port();
        let handle = thread::spawn(move || {
            let (mut socket, _) = listener.accept().expect("connection");
            let mut request = [0u8; 1024];
            let _ = socket.read(&mut request);
            let mut response = Vec::new();
            response.extend_from_slice(b"HTTP/1.1 200 OK");
            response.extend_from_slice(&[13, 10]);
            response.extend_from_slice(b"Content-Length: ");
            response.extend_from_slice(body.len().to_string().as_bytes());
            response.extend_from_slice(&[13, 10, 13, 10]);
            response.extend_from_slice(body);
            socket.write_all(&response).expect("response");
        });
        (port, handle)
    }

    #[test]
    fn a_download_is_hashed_before_it_gets_its_final_name() {
        let (port, server) = serve(b"voice bytes");
        // Scratch files live under target/tmp: the system temp directory is
        // not writable from a sandboxed checkout (and need not be).
        let dir = Path::new(env!("CARGO_MANIFEST_DIR"))
            .join("target")
            .join("tmp")
            .join(format!("pinest-download-{}", std::process::id()));
        let _ = std::fs::remove_dir_all(&dir);
        let path = dir.join("model.gguf");
        let sha = hex(Sha256::digest(b"voice bytes").as_slice());
        let mut progress = Vec::new();
        fetch(
            &format!("http://127.0.0.1:{port}/model"),
            &path,
            &sha,
            &mut |received, total| progress.push((received, total)),
        )
        .expect("download");
        assert_eq!(fs::read(&path).expect("file"), b"voice bytes");
        assert!(!path.with_extension("gguf.part").exists());
        assert_eq!(progress.last().copied(), Some((11, Some(11))));
        server.join().expect("server");

        let (port, server) = serve(b"voice bytes");
        let wrong = format!("http://127.0.0.1:{port}/model");
        let error = fetch(&wrong, &path, &"00".repeat(32), &mut |_, _| {}).expect_err("mismatch");
        assert!(error.contains("SHA-256"), "{error}");
        assert!(path.is_file(), "a previous verified file is left alone");
        server.join().expect("server");
        let _ = std::fs::remove_dir_all(&dir);
    }
}
