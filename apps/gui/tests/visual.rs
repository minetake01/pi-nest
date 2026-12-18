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
    // Keep scratch files inside the checkout: target/tmp is writable even
    // when the system temp directory is not.
    let dir = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("target")
        .join("tmp")
        .join(format!("pinest-gui-tests-{}", std::process::id()));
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
        .env("PI_NEST_DATA_DIR", dir.join("data"))
        .args([
            "--snap",
            snap.to_str().expect("snap path"),
            "--tree",
            tree.to_str().expect("tree path"),
            "--scene",
            scene,
            "--size",
            "1440x900",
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

    // The chat screen: one reading column, a folded run of tool calls, and the
    // status line under the composer instead of a status bar.
    let conversation = run_scene(&dir, "conversation");
    assert!(has(
        &conversation,
        "再接続時にイベントが欠損する問題を直してください。"
    ));
    assert!(has(&conversation, "思考 · 54 文字"));
    assert!(has(&conversation, "read"));
    assert!(has(&conversation, "チャット"));
    assert!(has(&conversation, "軌跡"));
    assert!(has(&conversation, "1 ターン"));
    assert!(!has(&conversation, "steering mode"));
    assert!(has(&conversation, "ファイルを添付"));

    // The composer carries files and Pi's slash commands: built-ins are the
    // client's, and the node's prompts/skills join them once it has said them.
    let commands = run_scene(&dir, "commands");
    assert!(has(&commands, "notes.md"));
    assert!(has(&commands, "×"));
    assert!(has(&commands, "/ コマンド"));
    assert!(has(&commands, "/model"));
    assert!(has(&commands, "/review"));
    assert!(has(&commands, "テンプレート"));
    assert!(has(&commands, "スキル"));

    // Session Monitor notes in the chat carry their phase, model and the
    // Memory units they read; provenance is not repeated on the note.
    let monitor = run_scene(&dir, "monitor");
    assert!(has(&monitor, "監視"));
    assert!(has(&monitor, "既存の方針を確認して"));
    assert!(has(&monitor, "Hub DB へ直接アクセスしようとしている"));
    assert!(has(&monitor, "初期"));
    assert!(has(&monitor, "定期"));
    assert!(has(&monitor, "monitor-llm"));
    assert!(has(&monitor, "monitor-decision"));
    assert!(has(&monitor, "Memory: mem-boundary-1"));
    assert!(!has(&monitor, "observer"));

    // A session waiting on a person is one whose agent asked for permission
    // the gate would not grant: the request and its options are drawn.
    let needs_human = run_scene(&dir, "needs-human");
    assert!(has(&needs_human, "承認待ち"));
    assert!(has(&needs_human, "bash · git push origin main"));
    assert!(has(&needs_human, "1回許可"));
    assert!(has(&needs_human, "拒否"));

    let streaming = run_scene(&dir, "streaming");
    assert!(has(&streaming, "停止"));
    assert!(has(&streaming, "停止"));
    assert!(has(&streaming, "実行中"));
    assert!(has(
        &streaming,
        "日本語のストリーミング応答を確認しています。"
    ));

    // The inbox: what waits, what runs, then everything by project.
    let mixed = run_scene(&dir, "mixed");
    assert!(has(&mixed, "要対応"));
    assert!(has(&mixed, "実行中"));
    assert!(has(&mixed, "最近"));
    assert!(has(&mixed, "運用"));
    assert!(elements(&mixed).len() > 50);

    let closed = run_scene(&dir, "closed");
    assert!(has(&closed, "このセッションは終了済みです"));
    assert!(!has(&closed, "指示を入力…"));
    assert!(!has(&closed, "入力待ち"));

    // The composer screen replaced the new-session dialog: the main pane picks
    // project (or none, or a path), node, and the first turn's model around the
    // message box itself.
    let new_session = run_scene(&dir, "new-session");
    assert!(has(&new_session, "新規セッション"));
    assert!(has(&new_session, "プロジェクトなし"));
    assert!(has(&new_session, "node-win"));
    assert!(has(
        &new_session,
        "opencode-go/deepseek-v4.1-flash（デフォルト）"
    ));
    assert!(has(&new_session, "送信"));
    assert!(has(&new_session, "ファイルを添付"));
    // The first turn runs unattached: no hint line names the scratch directory
    // or the project path the session does not have yet.
    assert!(!has(&new_session, "一時ディレクトリで開始"));
    assert!(!has(&new_session, "C:\\work\\pinest · "));

    // Settings are a dialog of sections; the first one is the connection,
    // and it says where each value it shows came from.
    let settings = run_scene(&dir, "settings");
    for section in [
        "接続",
        "ローカルノード",
        "セッション監視",
        "表示",
        "音声入力",
        "通知",
        "情報",
    ] {
        assert!(has(&settings, section), "settings section {section}");
    }
    assert!(has(&settings, "UI トークン"));
    assert!(has(&settings, "読み込み元: ~/.pi-nest/runtime-env.json"));

    let recording = run_scene(&dir, "voice");
    assert!(has(&recording, "録音中"), "the recording state is drawn");
    assert!(has(&recording, "録音を停止"), "the microphone is present");

    let voice = run_scene(&dir, "settings-voice");
    for text in [
        "音声入力",
        "Whisper",
        "Parakeet",
        "Qwen3-ASR",
        "OpenAI 互換クラウド",
    ] {
        assert!(has(&voice, text), "voice settings has {text}");
    }

    let cloud = run_scene(&dir, "settings-voice-cloud");
    for text in [
        "Base URL",
        "API キー",
        "音声は Base URL のサーバーへ送信されます",
    ] {
        assert!(has(&cloud, text), "cloud voice settings has {text}");
    }

    let monitor = run_scene(&dir, "settings-session-monitor");
    for text in [
        "セッション監視",
        "モデルタイプ",
        "LLM",
        "判断モデル",
        "ベース URL",
        "モデル ID",
        "API キー",
        "保存済み（OS の資格情報ストア）",
        "ローカルノードの再起動で反映されます",
    ] {
        assert!(has(&monitor, text), "session monitor settings has {text}");
    }
    assert!(
        !strings(&monitor)
            .iter()
            .any(|text| text.contains("fixture-key")),
        "a saved API key must never be drawn"
    );
    let monitor_error = run_scene(&dir, "settings-session-monitor-error");
    assert!(has(&monitor_error, "LLM のベース URL を入力してください"));

    let long = run_scene(&dir, "long");
    assert!(has(&long, "質問 79"));
    assert!(has(&long, "80 ターン"));
    assert!(
        elements(&long).len() < 500,
        "long timeline should be virtualized, got {} elements",
        elements(&long).len()
    );

    // The scene the design draws: its own content, with the run folded and the
    // compaction marked, so the drawing and the window can be held together.
    let design = run_scene(&dir, "design");
    assert!(has(&design, "ほか 12 件のツール呼び出し · 1m04s"));
    assert!(has(&design, "guard で停止"));
    assert!(has(
        &design,
        "git push origin main は人間のレビュー前に実行できません（gate）"
    ));
    assert!(has(&design, "compaction · 214k → 18k tok"));
    assert!(has(&design, "GUI 改善のための現状分析"));
    assert!(has(&design, "要対応"));
    assert!(has(&design, "TofuCraft_Odyssey_MP"));

    let empty = run_scene(&dir, "empty");
    assert!(has(&empty, "セッションがありません"));
    assert!(has(&empty, "新規セッション"));
    assert!(!has(&empty, "入力待ち"));

    // The trajectory: turns with their numbers, and the guard verdict on the
    // step it stopped, together with the Session Monitor note about it.
    let trajectory = run_scene(&dir, "trajectory");
    assert!(has(&trajectory, "ターン 1"));
    assert!(has(&trajectory, "ターン 2"));
    assert!(has(&trajectory, "1 ツール"));
    assert!(has(&trajectory, "guard"));
    assert!(has(&trajectory, "文脈"));
    assert!(has(&trajectory, "エージェントへの返答"));
    assert!(has(&trajectory, "異常"));
    assert!(has(&trajectory, "すべて"));
    assert!(has(&trajectory, "同じステップへの監視ノート"));

    // The ops screen: nodes with their probe and epoch, Memory Runner runs, Memory.
    let ops = run_scene(&dir, "ops");
    assert!(has(&ops, "ノード"));
    assert!(has(&ops, "Memory Runner"));
    assert!(has(&ops, "Memory"));
    assert!(has(&ops, "オンライン"));
    assert!(has(&ops, "epoch"));
    assert!(has(&ops, "実行中のセッション"));
    assert!(has(&ops, "実行中のセッション"));

    // The overview with a completed Memory Runner run picked.
    let runner = run_scene(&dir, "ops-memory-runner");
    assert!(has(&runner, "memory/global"));
    assert!(has(&runner, "中断 · timeout"));
    assert!(has(&runner, "memory-835-1079"));
    assert!(has(&runner, "完了"));
    // What the run's applied Memory changes carry: scopes, lineage, sources
    // and the turn.
    assert!(has(&runner, "project +2 · 置換 1"));
    assert!(has(&runner, "← 置換 implementation-status-pi-nest"));
    assert!(has(&runner, "最終的に起動からこのセッションの流し込みまで"));
    assert!(has(&runner, "Memory Runner の実行"));
    assert!(has(&runner, "session_read 14"));
    assert!(has(&runner, "v0.1.0 · 稼働"));

    let memory = run_scene(&dir, "ops-memory");
    assert!(has(&memory, "global-engineering-principles"));
    assert!(has(&memory, "退役"));
    assert!(has(&memory, "読み取り専用"));
    assert!(has(&memory, "project:p-pinest"));

    let _ = fs::remove_dir_all(&dir);
}
