//! Headless scene checks. These drive the real binary and assert its element
//! tree, which is the deterministic surface Rune exposes for visual work.
//!
//! Set `PINEST_SKIP_VISUAL=1` on a machine without a D3D12/WARP adapter.

use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;

use serde_json::Value;

fn binary() -> &'static str {
    env!("CARGO_BIN_EXE_pinest-gui")
}

fn temp_dir() -> PathBuf {
    let dir = std::env::temp_dir().join(format!("pinest-gui-tests-{}", std::process::id()));
    let _ = fs::remove_dir_all(&dir);
    fs::create_dir_all(&dir).expect("create test directory");
    dir
}

fn run_scene(dir: &Path, scene: &str) -> Value {
    let tree = dir.join(format!("{scene}.json"));
    let snap = dir.join(format!("{scene}.png"));
    let output = Command::new(binary())
        .current_dir(env!("CARGO_MANIFEST_DIR"))
        .env_remove("PI_NEST_HUB_URL")
        .env_remove("PI_NEST_UI_TOKEN")
        .env("RUNE_SYSTEM_FONTS", "off")
        .args([
            "--snap",
            snap.to_str().expect("snap path"),
            "--tree",
            tree.to_str().expect("tree path"),
            "--scene",
            scene,
            "--size",
            "1280x820",
            "--scale",
            "1",
            "--theme",
            "dark",
            "--settle",
        ])
        .output()
        .expect("run pinest-gui");
    assert!(
        output.status.success(),
        "scene {scene} failed: {}\n{}",
        String::from_utf8_lossy(&output.stdout),
        String::from_utf8_lossy(&output.stderr)
    );
    let bytes = fs::read(&snap).expect("snapshot exists");
    assert!(
        bytes.starts_with(b"\x89PNG\r\n\x1a\n"),
        "scene {scene} did not write a PNG"
    );
    let value: Value =
        serde_json::from_slice(&fs::read(&tree).expect("tree exists")).expect("tree JSON");
    let warnings = value
        .get("warnings")
        .and_then(Value::as_array)
        .cloned()
        .unwrap_or_default();
    assert!(
        warnings.is_empty(),
        "scene {scene} has tree warnings: {warnings:?}"
    );
    value
}

fn collect_strings(value: &Value, out: &mut Vec<String>) {
    match value {
        Value::Array(items) => {
            for item in items {
                collect_strings(item, out);
            }
        }
        Value::Object(object) => {
            for key in ["text", "label", "key", "title"] {
                if let Some(text) = object.get(key).and_then(Value::as_str) {
                    out.push(text.to_owned());
                }
            }
            for value in object.values() {
                collect_strings(value, out);
            }
        }
        _ => {}
    }
}

fn strings(tree: &Value) -> Vec<String> {
    let mut out = Vec::new();
    collect_strings(tree, &mut out);
    out
}

fn has(tree: &Value, needle: &str) -> bool {
    strings(tree).iter().any(|text| text.contains(needle))
}

fn elements(tree: &Value) -> &[Value] {
    tree.get("elements")
        .and_then(Value::as_array)
        .map(Vec::as_slice)
        .unwrap_or(&[])
}

#[test]
fn scenes_have_the_expected_structure_and_text() {
    if std::env::var_os("PINEST_SKIP_VISUAL").is_some() {
        return;
    }
    let dir = temp_dir();

    let conversation = run_scene(&dir, "conversation");
    assert!(has(
        &conversation,
        "再接続時にイベントが欠損する問題を直してください。"
    ));
    assert!(has(&conversation, "Thinking · 54 chars"));
    assert!(has(&conversation, "read"));
    assert!(has(&conversation, "done"));
    assert!(has(&conversation, "最後の event id"));

    let proxy = run_scene(&dir, "proxy");
    assert!(has(&proxy, "Observer · shadow"));
    assert!(has(&proxy, "Observer · steer"));
    assert!(has(&proxy, "injected"));
    assert!(has(&proxy, "あなた · steer"));
    assert!(has(&proxy, "#u-proxy"));

    let needs_human = run_scene(&dir, "needs-human");
    assert!(has(&needs_human, "needs_human"));
    assert!(has(&needs_human, "最後の event_id を正にする"));
    assert!(has(&needs_human, "人間の判断待ち"));

    let streaming = run_scene(&dir, "streaming");
    assert!(has(&streaming, "steering mode"));
    assert!(has(&streaming, "停止"));
    assert!(has(&streaming, "running"));
    assert!(has(
        &streaming,
        "日本語のストリーミング応答を確認しています。"
    ));

    let mixed = run_scene(&dir, "mixed");
    assert!(has(&mixed, "needs_human"));
    assert!(has(&mixed, "active"));
    assert!(has(&mixed, "closed"));
    assert!(has(&mixed, "unknown node"));
    assert!(elements(&mixed).len() > 50);

    let closed = run_scene(&dir, "closed");
    assert!(has(&closed, "このセッションは終了済みです"));
    assert!(!has(&closed, "steering mode"));
    assert!(!has(&closed, "prompt mode"));

    let new_session = run_scene(&dir, "new-session");
    assert!(has(&new_session, "新規セッション"));
    assert!(has(&new_session, "ノードを選択"));
    assert!(has(&new_session, "セッションを作成"));

    let settings = run_scene(&dir, "settings");
    assert!(has(&settings, "PiNest に接続"));
    assert!(has(&settings, "UI token"));
    assert!(has(&settings, "runtime-env.json"));

    let long = run_scene(&dir, "long");
    assert!(has(&long, "質問 79"));
    assert!(has(&long, "160 items"));
    assert!(
        elements(&long).len() < 400,
        "long timeline should be virtualized, got {} elements",
        elements(&long).len()
    );

    let empty = run_scene(&dir, "empty");
    assert!(has(&empty, "セッションを選択してください"));
    assert!(has(&empty, "新規セッション"));
    assert!(!has(&empty, "prompt mode"));

    let _ = fs::remove_dir_all(&dir);
}
