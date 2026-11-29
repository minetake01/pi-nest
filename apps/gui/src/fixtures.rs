//! Deterministic scenes for `--snap` / `--tree` and for the first-run empty
//! state. No network is touched while a scene is active.

use serde_json::{Value, json};

use crate::app::{AppState, Connection};
use crate::model::{
    CanonicalEvent, EventMeta, NeedsHumanInfo, NodeProject, NodeSummary, Project, SessionSummary,
    SteeringEvidence,
};

const T0: &str = "2026-05-01T09:00:00.000Z";
const T1: &str = "2026-05-01T09:00:04.000Z";
const T2: &str = "2026-05-01T09:00:07.000Z";
const T3: &str = "2026-05-01T09:00:12.000Z";
const T4: &str = "2026-05-01T09:00:20.000Z";

pub fn apply_scene(state: &mut AppState, name: &str) {
    state.reset_fixture();
    match name {
        "empty" => {}
        "settings" => {
            state.show_settings = true;
            state.connection = Connection::Disconnected;
            state.token_input = rune::TextEdit::new("").secure();
        }
        "mixed" => mixed(state),
        "new-session" => {
            mixed(state);
            state.open_new_session();
        }
        "conversation" => conversation(state),
        "proxy" => proxy(state),
        "needs-human" => needs_human(state),
        "streaming" => streaming(state),
        "closed" => closed(state),
        "long" => long(state),
        _ => {}
    }
}

fn node(
    node_id: &str,
    host_os: &str,
    online: bool,
    projects: Vec<(&str, Option<&str>)>,
) -> NodeSummary {
    NodeSummary {
        node_id: node_id.to_owned(),
        host_os: host_os.to_owned(),
        online,
        projects: projects
            .into_iter()
            .map(|(project_id, path)| NodeProject {
                project_id: project_id.to_owned(),
                local_path: path.map(str::to_owned),
            })
            .collect(),
    }
}

fn project(project_id: &str, name: &str) -> Project {
    Project {
        project_id: project_id.to_owned(),
        name: name.to_owned(),
        aliases: Vec::new(),
        created_at: T0.to_owned(),
    }
}

fn summary(
    session_id: &str,
    node_id: &str,
    project_id: Option<&str>,
    status: &str,
    needs_human: bool,
    cwd: Option<&str>,
    updated_at: &str,
) -> SessionSummary {
    SessionSummary {
        session_id: session_id.to_owned(),
        parent_session_id: None,
        project_id: project_id.map(str::to_owned),
        node_id: node_id.to_owned(),
        status: status.to_owned(),
        needs_human,
        updated_at: updated_at.to_owned(),
        cwd: cwd.map(str::to_owned),
        title: None,
    }
}

fn meta(node_id: &str, project_id: Option<&str>) -> EventMeta {
    EventMeta {
        node_id: node_id.to_owned(),
        host_os: "windows".to_owned(),
        project_id: project_id.map(str::to_owned),
        git_head: Some("4f3c2a1".to_owned()),
        generation: 1,
    }
}

#[allow(clippy::too_many_arguments)]
fn event(
    event_id: &str,
    session_id: &str,
    ts: &str,
    actor: &str,
    kind: &str,
    payload: Value,
    node_id: &str,
    project_id: Option<&str>,
) -> CanonicalEvent {
    CanonicalEvent {
        event_id: event_id.to_owned(),
        session_id: session_id.to_owned(),
        parent_session_id: None,
        ts: ts.to_owned(),
        actor: actor.to_owned(),
        kind: kind.to_owned(),
        payload,
        meta: meta(node_id, project_id),
        seq: None,
    }
}

#[allow(clippy::too_many_arguments)]
fn entry_payload(
    entry_id: &str,
    parent_id: Option<&str>,
    ts: &str,
    entry: Value,
    text: &str,
    evidence: Vec<SteeringEvidence>,
) -> Value {
    json!({
        "entry": entry,
        "blob": null,
        "text": text,
        "entry_id": entry_id,
        "entry_type": "message",
        "parent_id": parent_id,
        "timestamp": ts,
        "evidence": evidence,
    })
}

fn user_event(
    session_id: &str,
    event_id: &str,
    node_id: &str,
    ts: &str,
    text: &str,
) -> CanonicalEvent {
    let entry = json!({
        "type": "message",
        "id": event_id,
        "parentId": null,
        "timestamp": ts,
        "message": { "role": "user", "content": text }
    });
    event(
        event_id,
        session_id,
        ts,
        "user",
        "entry",
        entry_payload(event_id, None, ts, entry, text, Vec::new()),
        node_id,
        None,
    )
}

fn assistant_event(
    session_id: &str,
    event_id: &str,
    node_id: &str,
    ts: &str,
    content: Value,
    stop_reason: &str,
) -> CanonicalEvent {
    let entry = json!({
        "type": "message",
        "id": event_id,
        "parentId": null,
        "timestamp": ts,
        "message": {
            "role": "assistant",
            "content": content,
            "stopReason": stop_reason,
            "usage": {
                "input": 1200,
                "output": 340,
                "cacheRead": 0,
                "cacheWrite": 0,
                "totalTokens": 1540,
                "cost": { "input": 0.01, "output": 0.02, "cacheRead": 0.0, "cacheWrite": 0.0, "total": 0.03 }
            }
        }
    });
    event(
        event_id,
        session_id,
        ts,
        "agent",
        "entry",
        entry_payload(event_id, None, ts, entry, "", Vec::new()),
        node_id,
        None,
    )
}

#[allow(clippy::too_many_arguments)]
fn tool_result_event(
    session_id: &str,
    event_id: &str,
    parent_id: &str,
    node_id: &str,
    ts: &str,
    tool_call_id: &str,
    tool_name: &str,
    text: &str,
    is_error: bool,
) -> CanonicalEvent {
    let entry = json!({
        "type": "message",
        "id": event_id,
        "parentId": parent_id,
        "timestamp": ts,
        "message": {
            "role": "toolResult",
            "toolCallId": tool_call_id,
            "toolName": tool_name,
            "content": [{ "type": "text", "text": text }],
            "isError": is_error
        }
    });
    event(
        event_id,
        session_id,
        ts,
        "agent",
        "entry",
        entry_payload(event_id, Some(parent_id), ts, entry, text, Vec::new()),
        node_id,
        None,
    )
}

fn meta_event(session_id: &str, node_id: &str, cwd: &str) -> CanonicalEvent {
    event(
        &format!("{session_id}:meta"),
        session_id,
        T0,
        "system",
        "session_meta",
        json!({ "cwd": cwd, "title": null, "git_branch": "main", "generation": 1 }),
        node_id,
        None,
    )
}

fn mixed(state: &mut AppState) {
    state.install_fixture(
        node(
            "node-win",
            "windows",
            true,
            vec![("p-pinest", Some("C:\\work\\pinest")), ("p-global", None)],
        ),
        Some(project("p-pinest", "PiNest")),
        summary(
            "s-conv",
            "node-win",
            Some("p-pinest"),
            "idle",
            false,
            Some("C:\\work\\pinest"),
            T4,
        ),
        &conversation_events("s-conv", "node-win", "C:\\work\\pinest"),
        true,
    );
    state.install_fixture(
        node(
            "node-mac",
            "macos",
            false,
            vec![("p-mac", Some("/Users/minet/src/pi"))],
        ),
        Some(project("p-mac", "pi")),
        summary(
            "s-offline",
            "node-mac",
            Some("p-mac"),
            "idle",
            false,
            Some("/Users/minet/src/pi"),
            T3,
        ),
        &[user_event(
            "s-offline",
            "off-u",
            "node-mac",
            T0,
            "オフラインの履歴",
        )],
        false,
    );
    state.install_fixture(
        node("node-ghost", "linux", false, vec![]),
        None,
        summary("s-ghost", "node-ghost", None, "needs_human", true, None, T2),
        &[],
        false,
    );
    state.install_fixture(
        node(
            "node-win",
            "windows",
            true,
            vec![("p-pinest", Some("C:\\work\\pinest"))],
        ),
        None,
        summary(
            "s-active",
            "node-win",
            Some("p-pinest"),
            "active",
            false,
            Some("C:\\work\\pinest"),
            T1,
        ),
        &[user_event(
            "s-active",
            "active-u",
            "node-win",
            T0,
            "実行中のターン",
        )],
        false,
    );
    state.install_fixture(
        node(
            "node-win",
            "windows",
            true,
            vec![("p-pinest", Some("C:\\work\\pinest"))],
        ),
        None,
        summary(
            "s-closed",
            "node-win",
            Some("p-pinest"),
            "closed",
            false,
            Some("C:\\work\\pinest"),
            T1,
        ),
        &[],
        false,
    );
    state.install_fixture(
        node("node-missing", "linux", false, vec![]),
        None,
        summary("s-unknown", "node-missing", None, "idle", false, None, T0),
        &[],
        false,
    );
    state.nodes.retain(|node| node.node_id != "node-missing");
}

fn conversation(state: &mut AppState) {
    let events = conversation_events("s-conv", "node-win", "C:\\work\\pinest");
    state.install_fixture(
        node(
            "node-win",
            "windows",
            true,
            vec![("p-pinest", Some("C:\\work\\pinest"))],
        ),
        Some(project("p-pinest", "PiNest")),
        summary(
            "s-conv",
            "node-win",
            Some("p-pinest"),
            "idle",
            false,
            Some("C:\\work\\pinest"),
            T4,
        ),
        &events,
        true,
    );
}

fn conversation_events(session_id: &str, node_id: &str, cwd: &str) -> Vec<CanonicalEvent> {
    let user = user_event(
        session_id,
        "u-1",
        node_id,
        T0,
        "再接続時にイベントが欠損する問題を直してください。まず原因を説明してから、修正を入れてください。",
    );
    let assistant = assistant_event(
        session_id,
        "a-1",
        node_id,
        T1,
        json!([
            { "type": "thinking", "thinking": "WS の購読は after_event_id で再接続している。HTTP 履歴との境界を確認する必要がある。" },
            { "type": "text", "text": "原因は `subscribe` の前に履歴を読まず、ライブ通知だけを信じていたことです。\n\n`/api/events` で `after_event_id` まで読み、そのカーソルで購読すると欠損しません。" },
            { "type": "toolCall", "id": "call-read-1", "name": "read", "arguments": { "path": "packages/hub/src/server/websocket.ts" } }
        ]),
        "toolUse",
    );
    let result = tool_result_event(
        session_id,
        "tr-1",
        "a-1",
        node_id,
        T2,
        "call-read-1",
        "read",
        "subscribe(session_id, after_event_id) は event-stream の queue 内で catch-up する。",
        false,
    );
    let assistant2 = assistant_event(
        session_id,
        "a-2",
        node_id,
        T3,
        json!([
            { "type": "thinking", "thinking": "UI 側は履歴の最後の event_id を保存し、再接続時にそれを使う。" },
            { "type": "text", "text": "修正方針は次のとおりです。\n\n1. 履歴を HTTP で `after_event_id` までページングする\n2. 最後の event id で `_hub/sessions.subscribe` する\n3. 再接続時も同じカーソルから再購読する\n\n```rust\nlet cursor = last_event_id.clone();\nsubscribe(session_id, cursor);\n```\n\nこれでライブと履歴の境界が一意になります。" }
        ]),
        "stop",
    );
    vec![
        meta_event(session_id, node_id, cwd),
        user,
        assistant,
        result,
        assistant2,
    ]
}

fn proxy(state: &mut AppState) {
    let mut events = conversation_events("s-proxy", "node-win", "C:\\work\\pinest");
    let evidence = vec![
        SteeringEvidence {
            event_id: "u-proxy".to_owned(),
            quote: "既存の方針では、UI から Hub DB に直接触れない".to_owned(),
        },
        SteeringEvidence {
            event_id: "u-proxy".to_owned(),
            quote: "ACP over WebSocket と HTTP API だけで完結させる".to_owned(),
        },
    ];
    events.push(user_event(
        "s-proxy",
        "u-proxy",
        "node-win",
        T0,
        "既存の方針を確認して、UI の境界を壊さないでください。",
    ));
    events.push(event(
        "pd-shadow",
        "s-proxy",
        T1,
        "proxy",
        "proxy_decision",
        json!({
            "mode": "shadow",
            "stage": 2,
            "decision": "steer",
            "hook": "turn_end",
            "signal": "contradiction",
            "content": "Hub DB へ直接アクセスしようとしている。ACP/HTTP の境界に戻すべき。",
            "evidence": evidence,
            "unit_ids": ["mem-boundary-1"],
            "reason": "設計原則「単方向依存とホスト非依存」に反する"
        }),
        "node-win",
        Some("p-pinest"),
    ));
    events.push(event(
        "pd-active",
        "s-proxy",
        T2,
        "proxy",
        "proxy_decision",
        json!({
            "mode": "active",
            "stage": 2,
            "decision": "steer",
            "hook": "turn_end",
            "signal": "contradiction",
            "content": "UI は `/api/events` と `_hub/sessions.subscribe` だけを使います。DB には触れません。",
            "evidence": evidence,
            "unit_ids": ["mem-boundary-1"],
            "reason": "既存の境界を維持する"
        }),
        "node-win",
        Some("p-pinest"),
    ));
    let steer_entry = json!({
        "type": "message",
        "id": "steer-a",
        "parentId": null,
        "timestamp": T2,
        "message": { "role": "user", "content": "UI は `/api/events` と `_hub/sessions.subscribe` だけを使います。DB には触れません。" }
    });
    events.push(event(
        "steer-a",
        "s-proxy",
        T2,
        "proxy",
        "steer",
        entry_payload(
            "steer-a",
            None,
            T2,
            steer_entry,
            "UI は `/api/events` と `_hub/sessions.subscribe` だけを使います。DB には触れません。",
            evidence,
        ),
        "node-win",
        Some("p-pinest"),
    ));
    let human_steer = json!({
        "type": "message",
        "id": "steer-human",
        "parentId": null,
        "timestamp": T3,
        "message": { "role": "user", "content": "いったん shadow の提案だけ残して、active は次回にしてください。" }
    });
    events.push(event(
        "steer-human",
        "s-proxy",
        T3,
        "user",
        "steer",
        entry_payload(
            "steer-human",
            None,
            T3,
            human_steer,
            "いったん shadow の提案だけ残して、active は次回にしてください。",
            Vec::new(),
        ),
        "node-win",
        Some("p-pinest"),
    ));
    state.install_fixture(
        node(
            "node-win",
            "windows",
            true,
            vec![("p-pinest", Some("C:\\work\\pinest"))],
        ),
        Some(project("p-pinest", "PiNest")),
        summary(
            "s-proxy",
            "node-win",
            Some("p-pinest"),
            "idle",
            false,
            Some("C:\\work\\pinest"),
            T4,
        ),
        &events,
        true,
    );
}

fn needs_human(state: &mut AppState) {
    let mut events = conversation_events("s-needs", "node-win", "C:\\work\\pinest");
    events.push(event(
        "nh-1",
        "s-needs",
        T4,
        "proxy",
        "needs_human",
        json!({
            "mode": "active",
            "stage": 2,
            "hook": "turn_end",
            "summary": "購読の再開位置を『最後の event_id』にするか『最後に表示した item』にするかで、履歴の重複と欠損が変わります。どちらを正にしますか？",
            "options": [
                "最後の event_id を正にする（欠損なし・重複は event_id で除去）",
                "最後に表示した item を正にする（表示優先・欠損を許容）"
            ],
            "evidence": [
                { "event_id": "u-1", "quote": "再接続時にイベントが欠損する問題を直してください。" }
            ],
            "unit_ids": ["mem-reconnect-1"]
        }),
        "node-win",
        Some("p-pinest"),
    ));
    state.install_fixture(
        node(
            "node-win",
            "windows",
            true,
            vec![("p-pinest", Some("C:\\work\\pinest"))],
        ),
        Some(project("p-pinest", "PiNest")),
        summary(
            "s-needs",
            "node-win",
            Some("p-pinest"),
            "needs_human",
            true,
            Some("C:\\work\\pinest"),
            T4,
        ),
        &events,
        true,
    );
    state.set_banner_fixture(NeedsHumanInfo {
        event_id: Some("nh-1".to_owned()),
        mode: "active".to_owned(),
        summary: "購読の再開位置を『最後の event_id』にするか『最後に表示した item』にするかで、履歴の重複と欠損が変わります。どちらを正にしますか？".to_owned(),
        options: vec![
            "最後の event_id を正にする（欠損なし・重複は event_id で除去）".to_owned(),
            "最後に表示した item を正にする（表示優先・欠損を許容）".to_owned(),
        ],
        evidence: vec![SteeringEvidence {
            event_id: "u-1".to_owned(),
            quote: "再接続時にイベントが欠損する問題を直してください。".to_owned(),
        }],
        unit_ids: vec!["mem-reconnect-1".to_owned()],
    });
}

fn streaming(state: &mut AppState) {
    let events = vec![
        meta_event("s-stream", "node-win", "C:\\work\\pinest"),
        user_event(
            "s-stream",
            "s-u",
            "node-win",
            T0,
            "長い日本語の応答をストリーミングで確認してください。",
        ),
    ];
    state.install_fixture(
        node(
            "node-win",
            "windows",
            true,
            vec![("p-pinest", Some("C:\\work\\pinest"))],
        ),
        Some(project("p-pinest", "PiNest")),
        summary(
            "s-stream",
            "node-win",
            Some("p-pinest"),
            "active",
            false,
            Some("C:\\work\\pinest"),
            T4,
        ),
        &events,
        true,
    );
    state.mark_running_fixture("長い日本語の応答をストリーミングで確認してください。".to_owned());
    if let Some(data) = state.selected_data_mut() {
        data.pending_prompt = Some(99);
        data.apply_update(&json!({
            "sessionUpdate": "tool_call",
            "toolCallId": "live-tool",
            "name": "read",
            "status": "in_progress",
            "rawInput": { "path": "packages/hub/src/server/websocket.ts" }
        }));
    }
}

fn closed(state: &mut AppState) {
    let mut events = vec![
        meta_event("s-closed", "node-win", "C:\\work\\pinest"),
        user_event("s-closed", "c-u", "node-win", T0, "終了したセッション"),
    ];
    events.push(event(
        "c-end",
        "s-closed",
        T4,
        "system",
        "session_end",
        json!({ "reason": "closed" }),
        "node-win",
        Some("p-pinest"),
    ));
    state.install_fixture(
        node(
            "node-win",
            "windows",
            true,
            vec![("p-pinest", Some("C:\\work\\pinest"))],
        ),
        Some(project("p-pinest", "PiNest")),
        summary(
            "s-closed",
            "node-win",
            Some("p-pinest"),
            "closed",
            false,
            Some("C:\\work\\pinest"),
            T4,
        ),
        &events,
        true,
    );
}

fn long(state: &mut AppState) {
    let mut events = vec![meta_event("s-long", "node-win", "C:\\work\\pinest")];
    for index in 0..80 {
        let ts = format!("2026-05-01T09:{:02}:00.000Z", index % 60);
        let user_id = format!("l-u-{index}");
        let assistant_id = format!("l-a-{index}");
        events.push(user_event(
            "s-long",
            &user_id,
            "node-win",
            &ts,
            &format!("質問 {index}: 長い履歴のスクロールと日本語の折り返しを確認します。"),
        ));
        events.push(assistant_event(
            "s-long",
            &assistant_id,
            "node-win",
            &ts,
            json!([
                { "type": "text", "text": format!("回答 {index}: これは仮想行の高さと `stick_bottom` を確認するためのサンプルです。日本語の文章が自然に折り返される必要があります。") }
            ]),
            "stop",
        ));
    }
    state.install_fixture(
        node(
            "node-win",
            "windows",
            true,
            vec![("p-pinest", Some("C:\\work\\pinest"))],
        ),
        Some(project("p-pinest", "PiNest")),
        summary(
            "s-long",
            "node-win",
            Some("p-pinest"),
            "idle",
            false,
            Some("C:\\work\\pinest"),
            T4,
        ),
        &events,
        true,
    );
}
