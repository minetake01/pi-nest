//! Deterministic scenes for `--snap` / `--tree` and for the first-run empty
//! state. No network is touched while a scene is active.

use serde_json::{Value, json};

use crate::app::{AppState, AttachmentKind, ComposerAttachment, Connection};
use crate::config::Source;
use crate::model::{
    CanonicalEvent, EventMeta, NeedsHumanInfo, NodeProbe, NodeProject, NodeRuntime, NodeSummary,
    Project, SessionSummary, SteeringEvidence,
};

const T0: &str = "2026-05-01T09:00:00.000Z";
const T1: &str = "2026-05-01T09:00:04.000Z";
const T2: &str = "2026-05-01T09:00:07.000Z";
const T3: &str = "2026-05-01T09:00:12.000Z";
const T4: &str = "2026-05-01T09:00:20.000Z";

pub fn apply_scene(state: &mut AppState, name: &str) {
    state.reset_for_scene();
    // Scenes are frozen: relative times are measured from two minutes after the
    // last fixture event, so a snapshot does not change with the wall clock.
    state.freeze_wall_now(1_777_626_140.0);
    match name {
        "empty" => {}
        "settings" => {
            state.show_settings = true;
            state.connection = Connection::Disconnected;
            state.token_input = rune::TextEdit::new("").secure();
            // The connection page says where each value came from, so the
            // source is part of the scene: read from the startup config it
            // would name whatever the machine taking the snapshot happens to
            // have.
            state.startup.hub_url_source = Source::RuntimeEnv;
            state.startup.token_source = Source::RuntimeEnv;
        }
        "settings-models" | "settings-auth" | "settings-voice" | "settings-voice-cloud" => {
            settings_models(state);
            state.settings_section = match name {
                "settings-models" => crate::app::SettingsSection::Models,
                "settings-auth" => crate::app::SettingsSection::Auth,
                _ => crate::app::SettingsSection::Voice,
            };
            if name == "settings-voice-cloud" {
                state.settings.voice_engine = crate::config::VoiceEngine::Cloud;
            }
        }
        "mixed" => mixed(state),
        "new-session" => {
            mixed(state);
            state.open_new_session(None);
            // The composer's model picker reads the chosen node's listing, as
            // it would after `toggle_composer_model_menu` asked for it.
            let node_id = state
                .new_session
                .as_ref()
                .and_then(|composer| composer.node_id.clone())
                .expect("new-session fixture picks an online node");
            state
                .node_models
                .insert(node_id, crate::model::NodeModelsState::Loaded(few_models()));
        }
        "conversation" => {
            conversation(state);
            // The chat's model picker lists the owning node's models, as it
            // would once `_hub/nodes.models` answered.
            state.node_models.insert(
                "node-win".to_owned(),
                crate::model::NodeModelsState::Loaded(many_models()),
            );
        }
        "model-picker" => {
            // The chat's model menu open over a catalogue longer than the
            // window: the menu must stay inside the window and scroll.
            conversation(state);
            state.node_models.insert(
                "node-win".to_owned(),
                crate::model::NodeModelsState::Loaded(many_models()),
            );
            state.model_picker_open = Some("s-conv".to_owned());
        }
        "stress" => stress(state),
        "voice" => {
            conversation(state);
            state.voice_ui.status = crate::voice::Status::Recording;
            state.voice_ui.elapsed = 3.0;
        }
        "commands" => {
            conversation(state);
            // The slash menu and attachment chips, as a session that has
            // already heard its commands from the node would show them.
            state.draft = rune::TextEdit::new("/");
            state.draft.focused = true;
            state.attachments.push(ComposerAttachment {
                path: "C:\\work\\pinest\\notes.md".to_owned(),
                name: "notes.md".to_owned(),
                kind: AttachmentKind::Text("設計メモ".to_owned()),
            });
            if let Some(data) = state.selected_data_mut() {
                data.apply_update(&json!({
                    "sessionUpdate": "available_commands_update",
                    "availableCommands": [
                        {
                            "name": "review",
                            "description": "変更をレビューする",
                            "_meta": { "pi-nest/source": "prompt" }
                        },
                        {
                            "name": "skill:triage",
                            "description": "受信箱を整理する",
                            "_meta": { "pi-nest/source": "skill" }
                        }
                    ]
                }));
            }
        }
        "proxy" => proxy(state),
        "needs-human" => needs_human(state),
        "streaming" => streaming(state),
        "closed" => closed(state),
        "long" => long(state),
        "trajectory" => {
            mixed(state);
            trajectory(state);
        }
        "ops" => {
            mixed(state);
            ops(state);
        }
        "ops-memory" => {
            mixed(state);
            ops(state);
            state.ops_tab = crate::app::OpsTab::Memory;
            state.ops_selected = Some(crate::app::OpsSelection::MemoryUnit {
                scope: "global".to_owned(),
                id: "global-engineering-principles".to_owned(),
            });
        }
        "ops-meta" => {
            mixed(state);
            ops(state);
            // The drawing: the overview with the branched run picked.
            state.ops_tab = crate::app::OpsTab::Overview;
            state.ops_selected = Some(crate::app::OpsSelection::MetaRun(
                "meta-835-1079".to_owned(),
            ));
        }
        "inbox-many" => inbox_many(state),
        "design" => design(state),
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
        epoch: 18,
        registered_at: T0.to_owned(),
        last_seen_at: if online { T4 } else { T1 }.to_owned(),
        revision: Some("default".to_owned()),
        probe: Some(NodeProbe {
            ok: true,
            tools: vec![
                "session_list".to_owned(),
                "session_search".to_owned(),
                "session_read".to_owned(),
                "memory_search".to_owned(),
                "memory_get".to_owned(),
                "session_spawn".to_owned(),
                "session_status".to_owned(),
            ],
            hooks: vec![
                "session_start".to_owned(),
                "input".to_owned(),
                "tool_call".to_owned(),
                "message_update".to_owned(),
                "turn_end".to_owned(),
            ],
            memory_available: true,
            guard_blocked: Some(true),
            checked_at: T0.to_owned(),
            error: None,
        }),
        config: Some(NodeRuntime {
            observer_mode: "shadow".to_owned(),
            observer_gate_model: Some("opencode-go/deepseek-v4.1-flash".to_owned()),
            observer_model: Some("opencode-go/deepseek-v4.1-flash".to_owned()),
            guard_mode: "active".to_owned(),
            guard_allow: Vec::new(),
        }),
        sessions: Vec::new(),
        projects: projects
            .into_iter()
            .map(|(project_id, path)| NodeProject {
                project_id: project_id.to_owned(),
                local_path: path.map(str::to_owned),
            })
            .collect(),
    }
}

/// The local node online with one configured provider among several known
/// ones, as `_hub/nodes.models` answers it.
fn settings_models(state: &mut AppState) {
    state.show_settings = true;
    let node_id = state.local_node_id();
    state.nodes.push(node(&node_id, "windows", true, vec![]));
    let listing = crate::model::parse_nodes_models(&json!({
        "models": [
            { "provider": "opencode-go", "id": "deepseek-v4.1-flash", "name": "DeepSeek V4.1 Flash",
              "reasoning": true, "thinking_levels": ["off", "high"],
              "auth": { "configured": true, "source": "stored" } },
            { "provider": "opencode-go", "id": "kimi-k3", "name": "Kimi K3",
              "reasoning": true, "thinking_levels": ["off", "high"],
              "auth": { "configured": true, "source": "stored" } },
            { "provider": "anthropic", "id": "claude-haiku-5-5", "name": "Claude Haiku 5.5",
              "reasoning": true, "thinking_levels": ["off", "high"],
              "auth": { "configured": true, "source": "environment" } }
        ],
        "providers": [
            { "id": "anthropic", "name": "Anthropic",
              "auth": { "configured": true, "source": "environment" },
              "login_methods": ["api_key", "oauth"] },
            { "id": "openai-codex", "name": "OpenAI Codex",
              "auth": { "configured": false, "source": null }, "login_methods": ["oauth"] },
            { "id": "opencode-go", "name": "OpenCode Go",
              "auth": { "configured": true, "source": "stored" }, "login_methods": ["api_key"] },
            { "id": "openrouter", "name": "OpenRouter",
              "auth": { "configured": false, "source": null }, "login_methods": ["api_key", "oauth"] }
        ],
        "defaults": { "provider": "opencode-go", "model": "deepseek-v4.1-flash", "thinking_level": "high" }
    }))
    .expect("fixture listing parses");
    state
        .node_models
        .insert(node_id, crate::model::NodeModelsState::Loaded(listing));
}

/// A node listing with a handful of models, one without a credential.
fn few_models() -> crate::model::NodeModels {
    crate::model::parse_nodes_models(&json!({
        "models": [
            { "provider": "opencode-go", "id": "deepseek-v4.1-flash", "name": "DeepSeek V4.1 Flash",
              "reasoning": true, "thinking_levels": ["off", "high"],
              "auth": { "configured": true, "source": "stored" } },
            { "provider": "opencode-go", "id": "kimi-k3", "name": "Kimi K3",
              "reasoning": true, "thinking_levels": ["off", "high"],
              "auth": { "configured": true, "source": "stored" } },
            { "provider": "anthropic", "id": "claude-haiku-5-5", "name": "Claude Haiku 5.5",
              "reasoning": true, "thinking_levels": ["off", "high"],
              "auth": { "configured": true, "source": "environment" } },
            { "provider": "openai-codex", "id": "gpt-5-codex", "name": "GPT-5 Codex",
              "reasoning": true, "thinking_levels": ["off", "high"],
              "auth": { "configured": false, "source": null } }
        ],
        "providers": [],
        "defaults": { "provider": "opencode-go", "model": "deepseek-v4.1-flash" }
    }))
    .expect("fixture listing parses")
}

/// A node listing longer than any window is tall, as a provider with a whole
/// catalogue answers it: the menus that list it must scroll, not overflow.
fn many_models() -> crate::model::NodeModels {
    let mut models = Vec::new();
    for (index, name) in [
        "Claude Haiku 5.5",
        "MiniMax-M3",
        "Qwen3.7 Plus",
        "Qwen3.8 Flash",
        "Qwen3.8 Max",
        "Qwen4 Max",
        "Gemini 4 Argon",
        "Beam Free",
        "DeepSeek V4 Pro",
        "DeepSeek V4.1 Flash 1017",
        "DeepSeek V4.1 Flash",
        "Kimi K3",
        "GLM 5.2",
        "GPT-5.5 Codex Mini",
        "Grok 5 Fast Reasoning with an unusually long display name",
        "Mistral Large 4",
        "Llama 5 405B Instruct",
        "Command R++",
        "Phi-5 Medium",
        "Nova Premier",
        "Sonar Deep Research",
        "Jamba 2 Large",
        "Ernie 6 Turbo",
        "Hunyuan T2",
    ]
    .iter()
    .enumerate()
    {
        let id = name.to_lowercase().replace([' ', '.'], "-");
        models.push(json!({
            "provider": if index % 3 == 0 { "opencode-go" } else { "openrouter-provider-with-a-long-identifier" },
            "id": id,
            "name": name,
            "reasoning": true,
            "thinking_levels": ["off", "high"],
            "auth": { "configured": index != 7, "source": "stored" }
        }));
    }
    crate::model::parse_nodes_models(&json!({
        "models": models,
        "providers": [
            { "id": "opencode-go", "name": "OpenCode Go",
              "auth": { "configured": true, "source": "stored" }, "login_methods": ["api_key"] },
            { "id": "openrouter-provider-with-a-long-identifier", "name": "OpenRouter",
              "auth": { "configured": true, "source": "stored" }, "login_methods": ["api_key"] }
        ],
        "defaults": { "provider": "opencode-go", "model": "deepseek-v4-1-flash" }
    }))
    .expect("fixture listing parses")
}

/// Everything at the length that breaks a layout: long titles, project and
/// node names, a long model, long errors and notices under the composer, many
/// attachments with long names, long tool summaries and a long guard reason.
/// It exists so the layout checks see the content a live Hub can produce, not
/// only the drawing's tidy copy.
fn stress(state: &mut AppState) {
    let long_project = "an-extremely-long-project-name-that-keeps-going-and-going";
    let long_node = "build-agent-windows-arm64-east-japan-datacenter-07";
    let session = "s-stress-with-a-long-identifier";
    // A title as a first message can make it: a blank line first, then
    // several lines. The header and the inbox show it on one line.
    let title = "\n\nとても長いセッションのタイトルで、\nヘッダーとサイドバーの両方で省略されることを確認するための文章です\n2 行目";
    let mut events = vec![meta_event(session, long_node, "C:\\work\\long")];
    events.push(user_event(
        session,
        "st-u1",
        long_node,
        T0,
        &format!(
            "{title}。{}",
            "折り返しの確認のために同じ内容を繰り返します。".repeat(6)
        ),
    ));
    events.push(user_event(
        session,
        "st-u2",
        long_node,
        T0,
        "https://example.com/an/extremely/long/url/without/any/spaces/that/must/wrap/anywhere/inside/the/bubble/rather/than/overflow/its/edge/0123456789",
    ));
    events.push(assistant_event(
        session,
        "st-a1",
        long_node,
        T1,
        json!([
            { "type": "text", "text": "長い引数のツール呼び出しを並べます。" },
            { "type": "toolCall", "id": "st-c1", "name": "a_tool_with_a_rather_long_name", "arguments": { "path": "packages/an/extremely/deeply/nested/directory/structure/that/goes/on/and/on/file.ts" } },
            { "type": "toolCall", "id": "st-c2", "name": "bash", "arguments": { "command": "git push --force-with-lease origin feature/an-extremely-long-branch-name-for-testing-layout" } }
        ]),
        "toolUse",
    ));
    events.push(tool_result_event(
        session,
        "st-t1",
        "st-a1",
        long_node,
        T2,
        "st-c1",
        "a_tool_with_a_rather_long_name",
        "ok",
        false,
    ));
    events.push(tool_result_event(
        session,
        "st-t2",
        "st-a1",
        long_node,
        T2,
        "st-c2",
        "bash",
        "error: rejected",
        true,
    ));
    events.push(event(
        "st-guard",
        session,
        T2,
        "guard",
        "guard_decision",
        json!({
            "mode": "active",
            "outcome": "block",
            "action": "git.push.force",
            "detail": "人間のレビュー前に force push はできません。保護されたブランチへの強制プッシュは履歴を書き換えるため、レビューを経てから実行してください。",
            "tool_name": "bash",
            "tool_call_id": "st-c2",
            "command": "git push --force-with-lease origin feature/an-extremely-long-branch-name-for-testing-layout"
        }),
        long_node,
        Some("p-long"),
    ));
    events.push(event(
        "st-proxy",
        session,
        T3,
        "proxy",
        "proxy_decision",
        json!({
            "mode": "shadow",
            "stage": 2,
            "decision": "needs_human",
            "hook": "turn_end",
            "summary": "このステップは保護されたブランチの履歴を書き換えます。続行する前に人間の確認が必要です。判断の材料として、直前のレビュー結果と CI の状態を確認してください。",
            "evidence": [
                { "event_id": "st-u1", "quote": "とても長いセッションのタイトルで、ヘッダーとサイドバーの両方で省略されることを確認するための文章です。引用も長くなります。" }
            ],
            "unit_ids": ["an-extremely-long-memory-unit-identifier-one", "another-memory-unit-identifier-two"],
            "options": [
                "レビューを依頼してから force push する（推奨・時間がかかる）",
                "force push をやめて新しいブランチに push する",
                "このまま続行する"
            ]
        }),
        long_node,
        Some("p-long"),
    ));
    events.push(event(
        "st-compaction",
        session,
        T3,
        "system",
        "entry",
        entry_payload(
            "st-compaction",
            None,
            T3,
            json!({
                "type": "compaction",
                "id": "st-compaction",
                "timestamp": T3,
                "summary": "これまでの会話の要約がとても長い場合でも、境界線の中央の文字列は一行に収まり、両側の破線が残る必要があります。",
                "tokensBefore": 214_000,
                "tokensAfter": 18_000
            }),
            "これまでの会話の要約がとても長い場合でも、境界線の中央の文字列は一行に収まり、両側の破線が残る必要があります。",
            Vec::new(),
        ),
        long_node,
        Some("p-long"),
    ));
    state.install_session(
        node(
            long_node,
            "windows",
            true,
            vec![(
                "p-long",
                Some("C:\\work\\an-extremely-long-project-name-that-keeps-going-and-going"),
            )],
        ),
        Some(project("p-long", long_project)),
        summary(
            session,
            long_node,
            Some("p-long"),
            "needs_human",
            true,
            Some("C:\\work\\long"),
            T4,
        ),
        &events,
        true,
    );
    if let Some(data) = state.data.get_mut(session) {
        data.summary.title = Some(title.to_owned());
        data.model = Some(
            "openrouter-provider-with-a-long-identifier/an-extremely-long-model-identifier-v4.1-preview-2026-11"
                .to_owned(),
        );
    }
    if let Some(summary) = state
        .sessions
        .iter_mut()
        .find(|summary| summary.session_id == session)
    {
        summary.title = Some(title.to_owned());
    }
    for index in 0..5 {
        state.attachments.push(ComposerAttachment {
            path: format!("C:\\work\\long\\a-very-long-attachment-file-name-number-{index}.md"),
            name: format!("a-very-long-attachment-file-name-number-{index}.md"),
            kind: AttachmentKind::Text("x".to_owned()),
        });
    }
    state.composer_error = Some(
        "送信できませんでした: ノードが応答しません。接続を確認してから、もう一度送信してください。エラーの詳細: connection reset by peer (os error 10054) while writing the request body".to_owned(),
    );
    state.resume_needs_node = true;
    state.composer_notice = Some(
        "添付ファイルのうち 2 件はテキストとして読めなかったため、画像として送ります。大きな画像はノード側で縮小されます。".to_owned(),
    );
    state.last_error = Some(
        "Hub への要求が失敗しました: _hub/sessions.list がタイムアウトしました (30 秒)。ネットワークの状態を確認してください。".repeat(2),
    );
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
    state.install_session(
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
    state.install_session(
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
    state.install_session(
        node("node-ghost", "linux", false, vec![]),
        None,
        summary("s-ghost", "node-ghost", None, "needs_human", true, None, T2),
        &[],
        false,
    );
    state.install_session(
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
    state.install_session(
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
    state.install_session(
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
    state.install_session(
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
    state.install_session(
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
    state.install_session(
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
    state.show_needs_human(NeedsHumanInfo {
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
    state.install_session(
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
    state.show_streaming_reply();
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
    state.install_session(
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
    state.install_session(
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

/// A session with the things the trajectory exists for: two turns, a guard that
/// stopped a command, an observer that judged a step and one that failed, a
/// compaction, and the recorded cost of each turn.
fn trajectory(state: &mut AppState) {
    let session = "s-traj";
    let node_id = "node-win";
    let cwd = "C:\\work\\pinest";
    let mut events = vec![meta_event(session, node_id, cwd)];
    events.push(user_event(
        session,
        "t1-u",
        node_id,
        T0,
        "リリース前に何を確認すべき？",
    ));
    // Pi records the call (with its arguments) before its result.
    events.push(assistant_event(
        session,
        "t1-call",
        node_id,
        T0,
        json!([{ "type": "toolCall", "id": "call-guard", "name": "bash", "arguments": { "command": "git push origin main" } }]),
        "toolUse",
    ));
    events.push(event(
        "t1-tool",
        session,
        T1,
        "agent",
        "entry",
        entry_payload(
            "t1-tool",
            None,
            T1,
            json!({
                "type": "message",
                "id": "t1-tool",
                "parentId": "t1-u",
                "timestamp": T1,
                "message": {
                    "role": "toolResult",
                    "toolCallId": "call-guard",
                    "toolName": "bash",
                    "content": [{ "type": "text", "text": "release blocked" }],
                    "isError": false
                }
            }),
            "release blocked",
            Vec::new(),
        ),
        node_id,
        None,
    ));
    events.push(event(
        "t1-guard",
        session,
        T2,
        "guard",
        "guard_decision",
        json!({
            "mode": "active",
            "outcome": "block",
            "action": "git.push",
            "detail": "人間のレビュー前に release 操作はできません",
            "tool_name": "bash",
            "tool_call_id": "call-guard",
            "command": "git push origin main"
        }),
        node_id,
        None,
    ));
    events.push(event(
        "t1-judge-ok",
        session,
        T2,
        "proxy",
        "proxy_decision",
        json!({
            "mode": "shadow",
            "stage": 2,
            "decision": "silent",
            "hook": "tool_call",
            "evidence": [{ "event_id": "t1-u", "quote": "リリース前に何を確認すべき？" }],
            "unit_ids": ["global-release-checklist"],
            "summary": "妥当な確認手順",
            "duration_ms": 1200,
            "target_event_id": "t1-tool"
        }),
        node_id,
        None,
    ));
    events.push(event(
        "t1-judge-fail",
        session,
        T3,
        "proxy",
        "proxy_decision",
        json!({
            "mode": "shadow",
            "stage": 1,
            "decision": "silent",
            "hook": "turn_end",
            "evidence": [],
            "unit_ids": [],
            "error": "judge returned no JSON object",
            "duration_ms": 8000,
            "target_event_id": "t1-tool"
        }),
        node_id,
        None,
    ));
    events.push(event(
        "t1-usage",
        session,
        T3,
        "agent",
        "turn_usage",
        json!({
            "model": "opencode-go/deepseek-v4.1-flash",
            "input_tokens": 182_000,
            "output_tokens": 12_400,
            "cache_read_tokens": 1_204_000,
            "cache_write_tokens": 41_000,
            "reasoning_tokens": 3_100,
            "total_tokens": 1_439_400,
            "cost_usd": 0.041,
            "cost_from_provider": true,
            "turn": 1
        }),
        node_id,
        None,
    ));
    events.push(event(
        "t1-compaction",
        session,
        T3,
        "system",
        "entry",
        entry_payload(
            "t1-compaction",
            None,
            T3,
            json!({
                "type": "compaction",
                "id": "t1-compaction",
                "timestamp": T3,
                "summary": "214k → 18k tok",
                "tokensBefore": 214_000,
                "tokensAfter": 18_000
            }),
            "214k → 18k tok",
            Vec::new(),
        ),
        node_id,
        None,
    ));
    events.push(util_user_event(session, node_id, T4));
    events.push(event(
        "t2-usage",
        session,
        T4,
        "agent",
        "turn_usage",
        json!({
            "model": "opencode-go/deepseek-v4.1-flash",
            "input_tokens": 44_000,
            "output_tokens": 2_100,
            "cache_read_tokens": 210_000,
            "cache_write_tokens": 0,
            "reasoning_tokens": null,
            "total_tokens": 256_100,
            "cost_usd": 0.008,
            "cost_from_provider": true,
            "turn": 2
        }),
        node_id,
        None,
    ));
    state.install_session(
        node(node_id, "windows", true, vec![("p-pinest", Some(cwd))]),
        Some(project("p-pinest", "PiNest")),
        summary(
            session,
            node_id,
            Some("p-pinest"),
            "idle",
            false,
            Some(cwd),
            T4,
        ),
        &events,
        true,
    );
    if let Some(data) = state.data.get_mut(session) {
        data.turn = 2;
        data.model = Some("opencode-go/deepseek-v4.1-flash".to_owned());
        data.ownership = Some(crate::model::SessionOwnership {
            node_id: node_id.to_owned(),
            generation: 1,
            writer: None,
            node_online: true,
        });
    }
    state.session_tab = crate::app::SessionTab::Trajectory;
    state.traj_selected = Some("t1-guard:guard".to_owned());
}

fn util_user_event(session_id: &str, node_id: &str, ts: &str) -> CanonicalEvent {
    user_event(session_id, "t2-u", node_id, ts, "このまま進めて大丈夫？")
}

/// The ops screen with something in every section: two nodes (one offline), a
/// meta run that failed, Memory in two scopes with a retired unit.
fn ops(state: &mut AppState) {
    state.screen = crate::app::Screen::Ops;
    // As a desktop window supervising its own node would see it.
    state.local_node_status = crate::local_node::LocalNodeStatus::Running {
        pid: 5904,
        restarts: 1,
    };
    state.ops_node = Some("node-win".to_owned());
    state.memory = vec![
        crate::model::MemoryScope {
            scope: "global".to_owned(),
            revision: 4,
            updated_at: Some(T3.to_owned()),
            units: vec![
                crate::model::MemoryUnitRow {
                    id: "global-engineering-principles".to_owned(),
                    content: "開発の基本原則: fallback より Fail-Fast".to_owned(),
                    evidence_count: 5,
                    sources: vec![crate::model::MemoryUnitSource {
                        event_id: "ev-global-engineering-principles-1".to_owned(),
                        session_id: Some("s-conv".to_owned()),
                        actor: Some("user".to_owned()),
                        stated_at: T3.to_owned(),
                        quote: "fallback より Fail-Fast を優先してほしい".to_owned(),
                    }],
                    superseded_by: None,
                    unit_time: T3.to_owned(),
                },
                crate::model::MemoryUnitRow {
                    id: "user-prompting-style".to_owned(),
                    content: "対話・依頼のスタイル: 指示は最初に全部詰めず、短く".to_owned(),
                    evidence_count: 2,
                    sources: Vec::new(),
                    superseded_by: Some("global-engineering-principles".to_owned()),
                    unit_time: T2.to_owned(),
                },
                crate::model::MemoryUnitRow {
                    id: "global-review-checkpoints".to_owned(),
                    content: "設計の判断は描いた絵の上で確かめ、実装前に名前を固定する".to_owned(),
                    evidence_count: 3,
                    sources: Vec::new(),
                    superseded_by: None,
                    unit_time: T1.to_owned(),
                },
            ],
            tombstones: vec![crate::model::MemoryTombstone {
                id: "old-duplicate".to_owned(),
                reason: "重複".to_owned(),
                retired_at: T2.to_owned(),
            }],
            applied_patches: 2,
        },
        crate::model::MemoryScope {
            scope: "project:p-pinest".to_owned(),
            revision: 21,
            updated_at: Some(T4.to_owned()),
            units: vec![
                crate::model::MemoryUnitRow {
                    id: "pinest-wiring-gaps-audit".to_owned(),
                    content: "pi-nest は Phase 4 まで動くが実装の穴が残る".to_owned(),
                    evidence_count: 5,
                    sources: Vec::new(),
                    superseded_by: None,
                    unit_time: T4.to_owned(),
                },
                crate::model::MemoryUnitRow {
                    id: "pinest-observer-judge-fallback".to_owned(),
                    content: "observer の判定失敗はセッションを跨いで一つにまとめて報告する"
                        .to_owned(),
                    evidence_count: 2,
                    sources: Vec::new(),
                    superseded_by: None,
                    unit_time: T3.to_owned(),
                },
            ],
            tombstones: Vec::new(),
            applied_patches: 9,
        },
    ];
    // The drawing's four runs, oldest first as the Hub returns them, in the
    // record's own shape: they go through the same parser as a live answer.
    let at = |minutes: i64, seconds: i64| {
        (chrono::DateTime::parse_from_rfc3339(T0)
            .expect("fixture time")
            .with_timezone(&chrono::Utc)
            - chrono::Duration::minutes(minutes)
            + chrono::Duration::seconds(seconds))
        .to_rfc3339_opts(chrono::SecondsFormat::Millis, true)
    };
    let record = |run_id: &str,
                  from: u64,
                  to: u64,
                  count: u64,
                  sessions: u64,
                  minutes: i64,
                  seconds: i64| {
        json!({
            "run_id": run_id,
            "status": "completed",
            "from_seq": from,
            "to_seq": to,
            "from_event_id": format!("01a2{from:04}0b7e"),
            "from_session_id": "s-conv",
            "to_event_id": format!("01a2{to:04}6285"),
            "event_count": count,
            "session_count": sessions,
            "started_at": at(minutes, 0),
            "finished_at": at(minutes, seconds),
            "memory_ops": [],
            "turn": {
                "model": "deepseek-v4.1-flash",
                "total_tokens": 1_400_000,
                "tools": { "session_read": 14, "memory_search": 6, "memory_apply_patch": 1 }
            },
            "harness": "none",
            "test": "skipped",
            "shadow": "skipped",
            "promotion": "none"
        })
    };
    let put = |id: &str,
               scope: &str,
               supersedes: &[&str],
               session: &str,
               quote: &str,
               stated_at: &str| {
        json!({
            "op": "put",
            "id": id,
            "scope": scope,
            "supersedes": supersedes,
            "sources": [{
                "event_id": format!("ev-{id}"),
                "session_id": session,
                "actor": "user",
                "stated_at": stated_at,
                "quote": quote
            }]
        })
    };
    let mut failed = record("meta-362-536", 362, 536, 175, 3, 25, 600);
    failed["status"] = json!("failed");
    failed["error"] = json!("timeout");
    failed.as_object_mut().expect("record").remove("turn");
    let mut small = record("meta-537-592", 537, 592, 56, 1, 21, 101);
    small["memory_ops"] = json!([put(
        "pinest-hub-cursor",
        "project:p-pinest",
        &[],
        "s-conv",
        "履歴はカーソルから読む",
        T1
    )]);
    let mut branched = record("meta-835-1079", 835, 1079, 245, 2, 5, 310);
    branched["memory_ops"] = json!([
        put(
            "pi-nest-implementation-status-2026-11-30",
            "project:p-pinest",
            &["implementation-status-pi-nest"],
            "s-conv",
            "最終的に起動からこのセッションの流し込みまでやってもらえますか？",
            T1,
        ),
        put(
            "pi-nest-end-to-end-gaps-2026-11-30",
            "project:p-pinest",
            &[],
            "s-conv",
            "実装全体をレビューして、明らかに意図されているが未実装の機能…",
            T2,
        ),
        { "op": "retire", "id": "implementation-status-pi-nest", "reason": "置換" }
    ]);
    branched["turn"]["tools"]["harness_write_file"] = json!(2);
    branched["harness"] = json!("branch");
    branched["branch"] = json!("meta/835-1079");
    branched["commit"] = json!("7c1e0a2f93b1");
    branched["diff"] = json!({ "files": 2, "insertions": 18, "deletions": 4 });
    branched["test"] = json!("passed");
    branched["test_command"] = json!("pnpm test");
    branched["test_ms"] = json!(41_000);
    branched["shadow"] = json!("different");
    branched["promotion"] = json!("pending");
    branched["report"] = json!("meta-835-1079.md");
    let mut newest = record("meta-1080-1124", 1080, 1124, 45, 1, 0, 292);
    newest["memory_ops"] = json!([
        put(
            "pinest-gui-density",
            "project:p-pinest",
            &[],
            "s-conv",
            "一覧表示できる数が少ない",
            T3
        ),
        put(
            "pinest-gui-scale",
            "project:p-pinest",
            &[],
            "s-conv",
            "スケーラビリティに欠けます",
            T3
        ),
    ]);
    let events: Vec<Value> = [failed, small, branched, newest]
        .into_iter()
        .enumerate()
        .map(|(index, payload)| {
            json!({
                "event_id": format!("meta-ev-{index}"),
                "seq": 1125 + index,
                "ts": payload["finished_at"].clone(),
                "payload": payload
            })
        })
        .collect();
    state.meta_runs =
        crate::model::parse_meta_runs(json!({ "events": events }).to_string().as_bytes())
            .expect("the fixture's meta runs follow the contract");
    state.hub_info = Ok(crate::model::HubInfo {
        version: "0.1.0".to_owned(),
        started_at: "2026-04-28T06:00:00.000Z".to_owned(),
    });
    state.meta_cursor = crate::model::MetaCursor::At(1124);
    if let Some(node) = state.nodes.first_mut() {
        node.sessions = vec!["s-conv".to_owned()];
    }
    // A judge that keeps failing is one problem, not one per decision; the ops
    // screen says so once. Give it something to say.
    if let Some(data) = state.data.get_mut("s-conv") {
        data.apply_event(
            &event(
                "ops-judge-fail",
                "s-conv",
                T3,
                "proxy",
                "proxy_decision",
                json!({
                    "mode": "shadow",
                    "stage": 1,
                    "decision": "silent",
                    "hook": "turn_end",
                    "evidence": [],
                    "unit_ids": [],
                    "error": "judge returned no JSON object",
                    "duration_ms": 8000
                }),
                "node-win",
                Some("p-pinest"),
            ),
            true,
        );
    }
    if let Some(data) = state.data.get_mut("s-active") {
        data.ownership = Some(crate::model::SessionOwnership {
            node_id: "node-win".to_owned(),
            generation: 1,
            writer: Some(crate::model::OwnershipWriter {
                client_id: "gui-win".to_owned(),
                acquired_at: T1.to_owned(),
            }),
            node_online: true,
        });
    }
}

/// A thousand sessions across six projects and two nodes: the inbox is a
/// virtualised list, so this is the scene that proves the row count is the only
/// thing that scales.
fn inbox_many(state: &mut AppState) {
    for index in 0..6 {
        state
            .projects
            .push(project(&format!("p-{index}"), &format!("project-{index}")));
    }
    state.nodes.push(node(
        "node-win",
        "windows",
        true,
        vec![("p-0", Some("C:\\work\\p0")), ("p-1", Some("C:\\work\\p1"))],
    ));
    state.nodes.push(node(
        "node-mac",
        "macos",
        true,
        vec![("p-2", Some("/Users/minet/p2"))],
    ));
    for index in 0..1000 {
        let project = format!("p-{}", index % 6);
        let node_id = if index % 3 == 0 {
            "node-mac"
        } else {
            "node-win"
        };
        let needs_human = index % 37 == 0;
        let status = if needs_human {
            "needs_human"
        } else if index % 11 == 0 {
            "active"
        } else {
            "idle"
        };
        let mut summary = summary(
            &format!("s-{index:04}"),
            node_id,
            Some(&project),
            status,
            needs_human,
            Some(&format!("C:\\work\\{project}")),
            T4,
        );
        summary.title = Some(format!("セッション {index} の作業"));
        state.sessions.push(summary);
    }
}

/// The scene the design drawings show, reproduced: two nodes, three sessions
/// that want attention, five projects in 最近 (two of them folded shut), and the
/// transcript the chat drawing carries. It exists to compare the drawing and the
/// window side by side, so its content is the drawing's, not the Hub's.
fn design(state: &mut AppState) {
    let now = state.wall_now() as i64;
    let stamp = |minutes_ago: i64| -> String {
        let when = chrono::DateTime::from_timestamp(now - minutes_ago * 60, 0)
            .unwrap_or_default()
            .with_timezone(&chrono::Utc);
        when.to_rfc3339_opts(chrono::SecondsFormat::Millis, true)
    };
    for (id, name) in [
        ("p-pinest", "pi-nest"),
        ("p-comment", "comment-translator"),
        ("p-mc", "1124McInsightMCP"),
        ("p-tofu", "TofuCraft_Odyssey_MP"),
        ("p-hfo", "hfoconcert-lp"),
    ] {
        state.projects.push(project(id, name));
    }
    let mut win = node(
        "win-main",
        "windows",
        true,
        vec![("p-pinest", Some("D:\\Develop\\pi-nest"))],
    );
    win.sessions = vec![
        "design-chat".to_owned(),
        "design-1".to_owned(),
        "design-2".to_owned(),
    ];
    state.nodes.push(win);
    state.nodes.push(node(
        "mac-sub",
        "macos",
        false,
        vec![("p-pinest", Some("/Users/minet/pi-nest"))],
    ));

    let push = |state: &mut AppState,
                id: &str,
                project: &str,
                title: &str,
                status: &str,
                needs_human: bool,
                minutes_ago: i64| {
        let mut summary = summary(
            id,
            "win-main",
            Some(project),
            status,
            needs_human,
            Some("D:\\Develop\\pi-nest"),
            &stamp(minutes_ago),
        );
        summary.title = Some(title.to_owned());
        state.sessions.push(summary);
    };
    push(
        state,
        "design-needs",
        "p-pinest",
        "Hub の購読解除をどう設計するか",
        "needs_human",
        true,
        2,
    );

    push(
        state,
        "design-mc",
        "p-mc",
        "Minecraft 最新ビルドの動作確認",
        "active",
        false,
        41,
    );
    push(
        state,
        "design-mac",
        "p-pinest",
        "E2E が macOS で失敗する原因",
        "active",
        false,
        3,
    );
    push(
        state,
        "design-1",
        "p-pinest",
        "ノードがオフラインになる問題",
        "idle",
        false,
        7 * 60,
    );
    push(
        state,
        "design-2",
        "p-pinest",
        "GitHub にパブリック公開する準備",
        "idle",
        false,
        8 * 60,
    );
    push(
        state,
        "design-3",
        "p-pinest",
        "実装全体のレビュー",
        "idle",
        false,
        10 * 60,
    );
    push(
        state,
        "design-c1",
        "p-comment",
        "Zed エディタに対応させること",
        "idle",
        false,
        3 * 24 * 60,
    );
    push(
        state,
        "design-c2",
        "p-comment",
        "名前空間を minetake にできるか",
        "idle",
        false,
        3 * 24 * 60,
    );
    push(
        state,
        "design-c3",
        "p-comment",
        "markdown や選択範囲も翻訳",
        "idle",
        false,
        3 * 24 * 60,
    );
    push(
        state,
        "design-c4",
        "p-comment",
        "コメントや文字列をホバー時に翻訳",
        "idle",
        false,
        4 * 24 * 60,
    );
    push(
        state,
        "design-m1",
        "p-mc",
        "Minecraft のチャンク取得が遅い",
        "idle",
        false,
        2 * 24 * 60,
    );
    push(
        state,
        "design-m2",
        "p-mc",
        "/audit-inconsistencies の結果対応",
        "idle",
        false,
        3 * 24 * 60,
    );
    push(
        state,
        "design-m3",
        "p-mc",
        "GitHub Actions の E2E が失敗",
        "idle",
        false,
        3 * 24 * 60,
    );
    for index in 0..5 {
        let id = format!("design-t{index}");
        let mut summary = summary(
            &id,
            "win-main",
            Some("p-tofu"),
            "idle",
            false,
            Some("D:\\Develop\\tofu"),
            &stamp(5 * 24 * 60),
        );
        summary.title = Some(format!("Tofu の作業 {index}"));
        state.sessions.push(summary);
    }
    for index in 0..12 {
        let id = format!("design-h{index}");
        let mut summary = summary(
            &id,
            "win-main",
            Some("p-hfo"),
            "idle",
            false,
            Some("D:\\Develop\\hfoconcert"),
            &stamp(6 * 24 * 60),
        );
        summary.title = Some(format!("hfoconcert の作業 {index}"));
        state.sessions.push(summary);
    }
    state
        .collapsed_projects
        .insert("TofuCraft_Odyssey_MP".to_owned());
    state.collapsed_projects.insert("hfoconcert-lp".to_owned());

    // The transcript the chat drawing carries.
    let session = "design-chat";
    let node_id = "win-main";
    let mut events = vec![meta_event(session, node_id, "D:\\Develop\\pi-nest")];
    events.push(user_event(
        session,
        "d-u1",
        node_id,
        &stamp(12),
        "GUI を改善したいので、取れる情報をすべて取って分析してもらえますか？",
    ));
    // The drawing's run: pwsh 0.8s, read 0.1s, twelve more calls over 1m04s,
    // then the push the guard stops. Each call is asked for by the assistant
    // entry and answered by a result entry, the way Pi records them.
    let at = |seconds_ago: i64| -> String {
        let when = chrono::DateTime::from_timestamp(now - 11 * 60 + 90 - seconds_ago, 0)
            .unwrap_or_default()
            .with_timezone(&chrono::Utc);
        when.to_rfc3339_opts(chrono::SecondsFormat::Millis, true)
    };
    let at_ms = |seconds_ago: i64, millis: i64| -> String {
        let when = chrono::DateTime::from_timestamp_millis(
            (now - 11 * 60 + 90 - seconds_ago) * 1000 + millis,
        )
        .unwrap_or_default()
        .with_timezone(&chrono::Utc);
        when.to_rfc3339_opts(chrono::SecondsFormat::Millis, true)
    };
    let mut calls = vec![
        json!({ "type": "text", "text": "まずワークスペースの構成と、実 Hub のデータ量を確認します。" }),
        json!({ "type": "toolCall", "id": "call-1", "name": "pwsh", "arguments": { "description": "List workspace structure and git status", "command": "git status" } }),
        json!({ "type": "toolCall", "id": "call-2", "name": "read", "arguments": { "path": "README.md" } }),
    ];
    for index in 0..12 {
        calls.push(json!({ "type": "toolCall", "id": format!("call-x{index}"), "name": "read", "arguments": { "path": "src/lib.rs" } }));
    }
    calls.push(json!({ "type": "toolCall", "id": "call-3", "name": "bash", "arguments": { "command": "git push origin main" } }));
    events.push(assistant_event(
        session,
        "d-a1",
        node_id,
        &at(80),
        Value::Array(calls),
        "toolUse",
    ));
    let mut result = |id: &str, call: &str, name: &str, ts: String, text: &str| {
        events.push(tool_result_event(
            session, id, "d-a1", node_id, &ts, call, name, text, false,
        ));
    };
    result("d-t1", "call-1", "pwsh", at_ms(80, 800), "git status");
    result("d-t2", "call-2", "read", at_ms(80, 900), "README.md");
    for index in 0..12 {
        result(
            &format!("d-extra{index}"),
            &format!("call-x{index}"),
            "read",
            at_ms(80 - (index + 1) * 64 / 12, 900),
            "src/lib.rs",
        );
    }
    result("d-t3", "call-3", "bash", at(14), "blocked");
    events.push(event(
        "d-guard",
        session,
        &stamp(9),
        "guard",
        "guard_decision",
        json!({
            "mode": "active",
            "outcome": "block",
            "action": "git.push",
            "detail": "人間のレビュー前に実行できません",
            "tool_name": "bash",
            "tool_call_id": "call-3",
            "command": "git push origin main"
        }),
        node_id,
        Some("p-pinest"),
    ));
    // A compaction boundary, as the drawing marks one.
    events.push(event(
        "d-compaction",
        session,
        &stamp(8),
        "system",
        "entry",
        entry_payload(
            "d-compaction",
            None,
            &stamp(8),
            json!({
                "type": "compaction",
                "id": "d-compaction",
                "timestamp": stamp(8),
                "summary": "214k → 18k tok",
                "tokensBefore": 214_000,
                "tokensAfter": 18_000
            }),
            "214k → 18k tok",
            Vec::new(),
        ),
        node_id,
        Some("p-pinest"),
    ));
    events.push(assistant_event(
        session,
        "d-a2",
        node_id,
        &stamp(8),
        json!([{ "type": "text", "text": "実データの集計が終わりました。observer の判定 464 件はすべて失敗しています……" }]),
        "stop",
    ));
    events.push(event(
        "d-usage",
        session,
        &stamp(8),
        "agent",
        "turn_usage",
        json!({
            "model": "deepseek-v4.1-flash",
            "input_tokens": 182_000,
            "output_tokens": 12_400,
            "cache_read_tokens": 1_204_000,
            "cache_write_tokens": 41_000,
            "reasoning_tokens": null,
            "total_tokens": 11_740_000,
            "cost_usd": 0.09,
            "cost_from_provider": true,
            "turn": 1
        }),
        node_id,
        Some("p-pinest"),
    ));
    state.install_session(
        node(
            "win-main",
            "windows",
            true,
            vec![("p-pinest", Some("D:\\Develop\\pi-nest"))],
        ),
        None,
        summary(
            session,
            "win-main",
            Some("p-pinest"),
            "active",
            false,
            Some("D:\\Develop\\pi-nest"),
            &stamp(12),
        ),
        &events,
        true,
    );
    if let Some(data) = state.data.get_mut(session) {
        data.summary.title = Some("GUI 改善のための現状分析".to_owned());
        data.turn = 1;
        data.model = Some("deepseek-v4.1-flash".to_owned());
        data.ownership = Some(crate::model::SessionOwnership {
            node_id: "win-main".to_owned(),
            generation: 1,
            writer: None,
            node_online: true,
        });
    }
    if let Some(state_summary) = state
        .sessions
        .iter_mut()
        .find(|summary| summary.session_id == session)
    {
        state_summary.title = Some("GUI 改善のための現状分析".to_owned());
    }
}
