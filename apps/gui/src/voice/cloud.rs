//! The cloud backend: an OpenAI-compatible `/audio/transcriptions` request.
//!
//! One endpoint shape covers OpenAI, Groq, Mistral and local servers that
//! speak the same API. The key is passed per request and never written to the
//! settings file.

use std::io::Read;
use std::time::{Duration, SystemTime, UNIX_EPOCH};

use super::wav;

pub fn transcribe(
    base_url: &str,
    model: &str,
    key: &str,
    language: Option<&str>,
    samples: &[f32],
) -> Result<String, String> {
    if base_url.trim().is_empty() {
        return Err("クラウドの Base URL が空です".to_owned());
    }
    if model.trim().is_empty() {
        return Err("クラウドのモデル名が空です".to_owned());
    }
    if key.trim().is_empty() {
        return Err("クラウドの API キーが未設定です".to_owned());
    }
    let url = endpoint(base_url);
    let audio = wav::encode(samples);
    let mut fields = vec![("model", model.trim()), ("response_format", "json")];
    if let Some(language) = language.map(str::trim).filter(|value| !value.is_empty()) {
        fields.push(("language", language));
    }
    let (content_type, body) = multipart(&fields, &audio);

    let tls = ureq::tls::TlsConfig::builder()
        .provider(ureq::tls::TlsProvider::NativeTls)
        .build();
    let config = ureq::Agent::config_builder()
        .timeout_global(Some(Duration::from_secs(300)))
        .http_status_as_error(false)
        .tls_config(tls)
        .build();
    let agent: ureq::Agent = config.into();
    let mut response = agent
        .post(&url)
        .header("Authorization", &format!("Bearer {}", key.trim()))
        .header("Accept", "application/json")
        .header("Content-Type", &content_type)
        .send(body)
        .map_err(|error| format!("{url} に接続できません: {error}"))?;
    let status = response.status().as_u16();
    let mut body = String::new();
    response
        .body_mut()
        .as_reader()
        .take(4 * 1024 * 1024)
        .read_to_string(&mut body)
        .map_err(|error| format!("{url} の応答を読めません: {error}"))?;
    if !(200..300).contains(&status) {
        return Err(format!(
            "{url} が HTTP {status} を返しました: {}",
            body.trim().chars().take(500).collect::<String>()
        ));
    }
    let value: serde_json::Value = serde_json::from_str(&body)
        .map_err(|error| format!("{url} の応答が JSON ではありません: {error}"))?;
    value
        .get("text")
        .and_then(serde_json::Value::as_str)
        .map(str::to_owned)
        .ok_or_else(|| "応答に text がありません".to_owned())
}

/// A multipart body with a known length, so the request goes out with
/// `Content-Length` rather than chunked. OpenAI-compatible servers accept
/// both, but a length makes the request readable by every proxy and test.
fn multipart(fields: &[(&str, &str)], audio: &[u8]) -> (String, Vec<u8>) {
    let crlf = String::from_utf8(vec![13u8, 10u8]).expect("CRLF");
    let stamp = SystemTime::now()
        .duration_since(UNIX_EPOCH)
        .map(|value| value.as_nanos())
        .unwrap_or_default();
    let boundary = format!("----pinest-{}-{stamp:x}", std::process::id());
    let mut body = Vec::with_capacity(audio.len() + 512);
    for (name, value) in fields {
        body.extend_from_slice(
            format!(
                "--{boundary}{crlf}Content-Disposition: form-data; name=\"{name}\"{crlf}{crlf}{value}{crlf}"
            )
            .as_bytes(),
        );
    }
    body.extend_from_slice(
        format!(
            "--{boundary}{crlf}Content-Disposition: form-data; name=\"file\"; filename=\"audio.wav\"{crlf}Content-Type: audio/wav{crlf}{crlf}"
        )
        .as_bytes(),
    );
    body.extend_from_slice(audio);
    body.extend_from_slice(format!("{crlf}--{boundary}--{crlf}").as_bytes());
    (format!("multipart/form-data; boundary={boundary}"), body)
}

/// `https://host/v1` + `/audio/transcriptions`; an endpoint already named is
/// left alone, so a provider with a different path still works.
pub fn endpoint(base_url: &str) -> String {
    let trimmed = base_url.trim().trim_end_matches('/');
    if trimmed.ends_with("/audio/transcriptions") {
        trimmed.to_owned()
    } else {
        format!("{trimmed}/audio/transcriptions")
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn an_openai_base_gets_the_transcription_path() {
        assert_eq!(
            endpoint("https://api.openai.com/v1"),
            "https://api.openai.com/v1/audio/transcriptions"
        );
        assert_eq!(
            endpoint("https://api.openai.com/v1/"),
            "https://api.openai.com/v1/audio/transcriptions"
        );
    }

    #[test]
    fn an_endpoint_that_is_already_named_is_kept() {
        assert_eq!(
            endpoint("http://127.0.0.1:8081/v1/audio/transcriptions"),
            "http://127.0.0.1:8081/v1/audio/transcriptions"
        );
    }

    #[test]
    fn posts_a_multipart_file_and_reads_the_text() {
        use std::io::{Read, Write};
        use std::net::TcpListener;
        use std::thread;

        let listener = TcpListener::bind("127.0.0.1:0").expect("listener");
        let port = listener.local_addr().expect("address").port();
        let server = thread::spawn(move || {
            use std::time::Duration;
            let (mut socket, _) = listener.accept().expect("connection");
            socket
                .set_read_timeout(Some(Duration::from_millis(2_000)))
                .expect("read timeout");
            let mut raw = Vec::new();
            let mut buffer = [0u8; 4096];
            loop {
                match socket.read(&mut buffer) {
                    Ok(0) => break,
                    Ok(read) => raw.extend_from_slice(&buffer[..read]),
                    Err(error)
                        if matches!(
                            error.kind(),
                            std::io::ErrorKind::WouldBlock | std::io::ErrorKind::TimedOut
                        ) =>
                    {
                        break;
                    }
                    Err(error) => panic!("request: {error}"),
                }
            }
            let request = String::from_utf8_lossy(&raw).into_owned();
            assert!(
                request.starts_with("POST /v1/audio/transcriptions"),
                "{request}"
            );
            assert!(request.contains("multipart/form-data"), "{request}");
            assert!(request.contains("name=\"model\""), "{request}");
            assert!(request.contains("gpt-4o-mini-transcribe"), "{request}");
            assert!(request.contains("filename=\"audio.wav\""), "{request}");
            let mut response = Vec::new();
            for line in [
                "HTTP/1.1 200 OK",
                "Content-Type: application/json",
                "Content-Length: 17",
                "Connection: close",
                "",
                "{\"text\":\"hello\"}",
            ] {
                response.extend_from_slice(line.as_bytes());
                response.extend_from_slice(&[13, 10]);
            }
            socket.write_all(&response).expect("response");
        });
        let text = transcribe(
            &format!("http://127.0.0.1:{port}/v1"),
            "gpt-4o-mini-transcribe",
            "test-key",
            Some("ja"),
            &[0.0; 160],
        )
        .expect("transcription");
        assert_eq!(text, "hello");
        server.join().expect("server");
    }
}
