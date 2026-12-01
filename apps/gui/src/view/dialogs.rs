//! The dialogs: settings and looking at one quoted event.
//!
//! They are few and each answers one question, so they live together.

use rune::{El, ScrollSpec, col, row, spacer, text};
use rune_kit::{Button, ButtonVariant, Kit, Switch, TextInput};

use crate::app::{AppState, Connection, EvidenceDetail, SettingsSection};
use crate::config::Source;
use crate::config::hostname_or_local;
use crate::tokens::{radius, size, space};

/// Settings, as a dialog over the window: the sections on the left, the one
/// chosen on the right. A new setting joins a section; a new kind of setting
/// adds one to the list, and the page stays one section tall.
pub fn settings(state: &AppState, k: &Kit, layer: &mut Vec<El>) {
    let mut nav = col()
        .key("settings-nav")
        .w(SETTINGS_NAV)
        .h_full()
        .py(space::S3)
        .px(space::S2)
        .gap(space::S1)
        .fill(k.c.bg_deep)
        .border_sides([0.0, size::HAIRLINE, 0.0, 0.0], k.c.border_base);
    for section in SettingsSection::ALL {
        let on = state.settings_section == section;
        nav = nav.child(
            row()
                .key(format!("settings-nav:{}", section.title()))
                .role("tab")
                .label(section.title())
                .checked(on)
                .w_full()
                .h(size::ROW)
                .px(space::S3)
                .center_y()
                .radius(radius::R1)
                .fill(if on { k.c.pressed } else { k.c.bg_deep })
                .hover_fill(if on { k.c.pressed } else { k.c.hover })
                .on_press(move |s: &mut AppState| s.set_settings_section(section))
                .child(text(section.title()).font(k.ty.ui).color(if on {
                    k.c.text_base
                } else {
                    k.c.text_muted
                })),
        );
    }

    let page = match state.settings_section {
        SettingsSection::Connection => connection_page(state, k),
        SettingsSection::LocalNode => local_node_page(state, k),
        SettingsSection::Models => models_page(state, k),
        SettingsSection::Auth => auth_page(state, k),
        SettingsSection::Display => display_page(state, k),
        SettingsSection::Notifications => notifications_page(state, k),
        SettingsSection::About => about_page(state, k),
    };
    let mut page = col()
        .key("settings-page")
        .w(SETTINGS_WIDTH - SETTINGS_NAV)
        .min_w(0.0)
        .h_full()
        .padding(space::S5)
        .gap(space::S4)
        .scroll(ScrollSpec::default())
        .child(
            text(state.settings_section.title())
                .font(k.ty.ui_medium)
                .color(k.c.text_base),
        )
        .children(page);
    if let Some(error) = &state.settings_error {
        page = page.child(note(
            &format!("設定を保存できませんでした: {error}"),
            k.c.danger.fg,
            k,
        ));
    }

    let body = row()
        .key("settings-body")
        .w_full()
        .h(SETTINGS_HEIGHT)
        .border_sides([size::HAIRLINE, 0.0, 0.0, 0.0], k.c.border_base)
        .child(nav)
        .child(page);
    let mut dialog = rune_kit::Dialog::new("settings", "設定")
        .width(SETTINGS_WIDTH)
        .fit()
        .open(true)
        .child(body);
    // With no token there is nothing behind the dialog to return to, so it
    // stays until one connects.
    if state.can_close_settings() {
        dialog = dialog
            .click_outside(true)
            .on_close(|s: &mut AppState| s.close_settings());
    }
    dialog.build(k, layer);

    // Dialogs over the settings dialog, when one is up.
    credential_dialog(state, k, layer);
    restart_confirm_dialog(state, k, layer);
}

/// The key-entry dialog. The field is write-only: the key leaves for the auth
/// child's stdin and is never stored in this process after the call.
fn credential_dialog(state: &AppState, k: &Kit, layer: &mut Vec<El>) {
    let Some(provider) = &state.credential_provider else {
        return;
    };
    rune_kit::Dialog::new("credential", "API キーの登録")
        .width(460.0)
        .fit()
        .open(true)
        .click_outside(true)
        .on_close(|s: &mut AppState| s.cancel_credential())
        .child(
            col()
                .padding(space::S5)
                .gap(space::S3)
                .child(
                    text(format!("{provider} の API キーを入力してください。キーはこの PC のノードの認証ストアに直接渡され、どこにも保存・表示されません。"))
                        .font(k.ty.small)
                        .color(k.c.text_muted)
                        .wrap_anywhere(),
                )
                .child(
                    TextInput::new(&state.credential_input)
                        .secure()
                        .placeholder("API キー")
                        .on_edit(|s: &mut AppState| &mut s.credential_input)
                        .on_submit(|s: &mut AppState, _tx| s.submit_credential())
                        .build(k)
                        .key("credential-input"),
                )
                .child(
                    row()
                        .w_full()
                        .gap(space::S2)
                        .justify_end()
                        .child(
                            Button::new("キャンセル")
                                .variant(ButtonVariant::Ghost)
                                .on_press(|s: &mut AppState| s.cancel_credential())
                                .build(k),
                        )
                        .child(
                            Button::new("登録")
                                .variant(ButtonVariant::Submit)
                                .on_press(|s: &mut AppState| s.submit_credential())
                                .build(k),
                        ),
                ),
        )
        .build(k, layer);
}

/// Asks before a restart that would kill running sessions. A restart of the
/// local node takes its child processes with it, so the sessions it owns are
/// gone; the person decides that, in words, not by inference.
fn restart_confirm_dialog(state: &AppState, k: &Kit, layer: &mut Vec<El>) {
    let Some(message) = state.restart_confirm.clone() else {
        return;
    };
    rune_kit::Dialog::new("restart-confirm", "再起動の確認")
        .width(460.0)
        .fit()
        .open(true)
        .child(
            col()
                .padding(space::S5)
                .gap(space::S3)
                .child(
                    text(message)
                        .font(k.ty.ui)
                        .color(k.c.text_base)
                        .wrap_anywhere(),
                )
                .child(
                    row()
                        .w_full()
                        .gap(space::S2)
                        .justify_end()
                        .child(
                            Button::new("キャンセル")
                                .variant(ButtonVariant::Ghost)
                                .on_press(|s: &mut AppState| s.cancel_restart())
                                .build(k),
                        )
                        .child(
                            Button::new("再起動する")
                                .variant(ButtonVariant::Danger)
                                .on_press(|s: &mut AppState| s.confirm_restart())
                                .build(k),
                        ),
                ),
        )
        .build(k, layer);
}

const SETTINGS_WIDTH: f32 = 760.0;
const SETTINGS_HEIGHT: f32 = 440.0;
const SETTINGS_NAV: f32 = 180.0;
/// Field labels in a settings page line up at this width.
const FIELD_KEY: f32 = 128.0;

fn connection_page(state: &AppState, k: &Kit) -> Vec<El> {
    let status = crate::view::connection_text(state);
    let mut out = vec![
        field(
            "状態",
            text(status).font(k.ty.small).color(if state.ws_ready() {
                k.c.success.fg
            } else {
                k.c.warning.fg
            }),
            k,
        ),
        field(
            "Hub URL",
            TextInput::new(&state.hub_url_input)
                .placeholder("http://127.0.0.1:8080")
                .on_edit(|s: &mut AppState| &mut s.hub_url_input)
                .build(k)
                .key("settings-hub-url"),
            k,
        ),
        source_note(state.startup.hub_url_source, k),
        field(
            "UI トークン",
            TextInput::new(&state.token_input)
                .placeholder("hub:ui スコープのトークン")
                .secure()
                .on_edit(|s: &mut AppState| &mut s.token_input)
                .build(k)
                .key("settings-token"),
            k,
        ),
        source_note(state.startup.token_source, k),
    ];
    if let Some(error) = &state.connect_error {
        out.push(note(error, k.c.danger.fg, k));
    }
    if let Some(warning) = &state.token_warning {
        out.push(note(warning, k.c.warning.fg, k));
    }
    if let Some(error) = &state.last_error {
        out.push(note(error, k.c.danger.fg, k));
    }
    out.push(
        row()
            .w_full()
            .gap(space::S3)
            .justify_end()
            .child(
                Button::new("保存済みトークンを削除")
                    .variant(ButtonVariant::Ghost)
                    .on_press(|s: &mut AppState| s.forget_saved_token())
                    .build(k),
            )
            .child(
                Button::new(if state.connection == Connection::Connecting {
                    "接続中…"
                } else {
                    "保存して接続"
                })
                .variant(ButtonVariant::Submit)
                .on_press_tx(|s: &mut AppState, tx| s.connect_from_settings(tx))
                .build(k)
                .key("settings-connect"),
            ),
    );
    out
}

fn local_node_page(state: &AppState, k: &Kit) -> Vec<El> {
    let enabled = state.settings.local_node;
    let mut out = vec![
        note(
            "この PC の pi-node をアプリが起動し、落ちたら再起動します。オフにすると、この PC はセッションを実行しません。",
            k.c.text_muted,
            k,
        ),
        field(
            "起動する",
            Switch::new(enabled)
                .label("ローカル pi-node")
                .on_toggle(move |s: &mut AppState| s.set_local_node_enabled(!enabled))
                .build(k),
            k,
        ),
        field(
            "状態",
            text(state.local_node_status.summary())
                .font(k.ty.small)
                .color(if state.local_node_status.is_failing() {
                    k.c.danger.fg
                } else {
                    k.c.text_base
                }),
            k,
        ),
        field(
            "ノード ID",
            text(
                state
                    .startup
                    .node_id
                    .clone()
                    .unwrap_or_else(|| "（ホスト名）".to_owned()),
            )
            .font(k.ty.mono)
            .color(k.c.text_base),
            k,
        ),
    ];
    let mode = state.startup.observer_mode.as_deref().unwrap_or("shadow");
    let mut modes = row().gap(space::S2);
    for (value, label) in [
        ("shadow", "shadow（記録のみ）"),
        ("active", "active（介入する）"),
    ] {
        let on = mode == value;
        modes = modes.child(
            Button::new(label)
                .variant(if on {
                    ButtonVariant::Contrast
                } else {
                    ButtonVariant::Outline
                })
                .on_press(move |s: &mut AppState| s.set_observer_mode(Some(value.to_owned())))
                .build(k)
                .key(format!("observer-mode:{value}")),
        );
    }
    out.push(field("observer", modes, k));
    out.push(field(
        "observer モデル",
        row()
            .w_full()
            .gap(space::S2)
            .center_y()
            .child(
                TextInput::new(&state.observer_model_input)
                    .placeholder("provider/model（空なら pi-node の既定）")
                    .on_edit(|s: &mut AppState| &mut s.observer_model_input)
                    .on_submit(|s: &mut AppState, _tx| s.apply_observer_model())
                    .build(k)
                    .key("settings-observer-model")
                    .grow(1.0),
            )
            .child(
                Button::new("適用")
                    .variant(ButtonVariant::Neutral)
                    .on_press(|s: &mut AppState| s.apply_observer_model())
                    .build(k),
            ),
        k,
    ));
    out.push(note(
        "observer の設定を変えると、ローカル pi-node は再起動します。",
        k.c.text_faint,
        k,
    ));
    // The guard is the safety net between the agent and the outside; the
    // operator decides how loose it sits. Changes need a restart, and the
    // restart asks before it kills running sessions.
    let guard_mode = state.startup.guard_mode.as_deref().unwrap_or("active");
    let mut guard_modes = row().gap(space::S2);
    for (value, label) in [
        ("active", "active（止める）"),
        ("shadow", "shadow（記録のみ）"),
    ] {
        let on = guard_mode == value;
        guard_modes = guard_modes.child(
            Button::new(label)
                .variant(if on {
                    ButtonVariant::Contrast
                } else {
                    ButtonVariant::Outline
                })
                .on_press(move |s: &mut AppState| s.set_guard_mode(value.to_owned()))
                .build(k)
                .key(format!("guard-mode:{value}")),
        );
    }
    out.push(field("guard", guard_modes, k));
    out.push(field(
        "guard 許可",
        col()
            .gap(space::S1)
            .child(
                TextInput::new(&state.guard_allow_input)
                    .placeholder("例: git.push, gh.pr.create（空なら何も許可しない）")
                    .on_edit(|s: &mut AppState| &mut s.guard_allow_input)
                    .on_submit(|s: &mut AppState, _tx| s.apply_guard_allow())
                    .build(k)
                    .key("settings-guard-allow")
                    .grow(1.0),
            )
            .child(
                text("guard が止める操作のうち、許可するものをカンマ区切りで。unverifiable は許可できません。")
                    .font(k.ty.small)
                    .color(k.c.text_faint),
            ),
        k,
    ));
    out.push(field(
        "ログ",
        text(crate::local_node::log_path().display().to_string())
            .font(k.ty.mono)
            .color(k.c.text_muted)
            .selectable(true)
            .wrap_anywhere(),
        k,
    ));
    out.push(
        row().w_full().justify_end().child(
            Button::new("再起動")
                .variant(ButtonVariant::Outline)
                .disabled(!enabled)
                .on_press(|s: &mut AppState| s.restart_local_node())
                .build(k),
        ),
    );
    out
}

/// The node's default model and thinking level. The node's agent settings
/// file is the one source; this writes it through `_hub/nodes.set_defaults`,
/// so a change needs no restart and applies to the next session anywhere.
fn models_page(state: &AppState, k: &Kit) -> Vec<El> {
    let mut out = vec![note(
        "新しいセッションの既定モデル。セッションごとの変更はチャット画面のモデル欄から行えます（そのセッションにだけ効きます）。",
        k.c.text_muted,
        k,
    )];
    // The local node is the one this screen edits; a remote node's defaults
    // are edited from the ops screen's node panel.
    let node_id = state
        .startup
        .node_id
        .clone()
        .unwrap_or_else(|| format!("gui-{}", hostname_or_local()));
    let online = state.nodes.iter().any(|n| n.node_id == node_id && n.online);
    if !online {
        out.push(note(
            &format!("ローカルノード ({node_id}) が接続されていません。接続後に変更できます。"),
            k.c.warning.fg,
            k,
        ));
    }
    let current = state
        .node_models
        .as_ref()
        .ok()
        .map(|(models, _)| models.len());
    out.push(field(
        "読み込み",
        row()
            .gap(space::S2)
            .center_y()
            .child(
                text(match current {
                    Some(count) => format!("{count} 個のモデルが利用可能"),
                    None => "モデル一覧を未取得".to_owned(),
                })
                .font(k.ty.small)
                .color(k.c.text_muted),
            )
            .child(
                Button::new("再読込")
                    .variant(ButtonVariant::Outline)
                    .disabled(!state.ws_ready())
                    .on_press(move |s: &mut AppState| {
                        s.node_models_open = Some(node_id.clone());
                        s.node_models = Err("読み込み中…".to_owned());
                        s.request_node_models(node_id.clone());
                    })
                    .build(k),
            ),
        k,
    ));
    out.push(field(
        "既定モデル",
        row()
            .w_full()
            .gap(space::S2)
            .center_y()
            .child(
                TextInput::new(&state.defaults_model_input)
                    .placeholder("provider/model（例: opencode-go/deepseek-v4.1-flash）")
                    .on_edit(|s: &mut AppState| &mut s.defaults_model_input)
                    .on_submit(|s: &mut AppState, _tx| s.apply_default_model())
                    .build(k)
                    .key("settings-default-model")
                    .grow(1.0),
            )
            .child(
                Button::new("保存")
                    .variant(ButtonVariant::Neutral)
                    .disabled(!state.ws_ready())
                    .on_press(|s: &mut AppState| s.apply_default_model())
                    .build(k),
            ),
        k,
    ));
    if let Ok((models, _)) = &state.node_models
        && !models.is_empty()
    {
        let mut list = col().gap(space::S1).pl(FIELD_KEY + space::S4);
        for model in models.iter().take(8) {
            let auth = if model.auth.configured {
                ""
            } else {
                "（未接続）"
            };
            let thinking = if model.reasoning && !model.thinking_levels.is_empty() {
                format!(" · thinking: {}", model.thinking_levels.join("/"))
            } else {
                String::new()
            };
            list = list.child(
                text(format!(
                    "· {} — {}{}{}",
                    model.id, model.name, auth, thinking
                ))
                .font(k.ty.small)
                .color(if model.auth.configured {
                    k.c.text_muted
                } else {
                    k.c.text_faint
                }),
            );
        }
        out.push(field("利用可能", list.max_w(f32::MAX), k));
    }
    out
}

/// Provider credentials. The key itself is typed on this machine and stored
/// by the node's own auth storage; the GUI never sees or holds it. A remote
/// node shows state only: its credentials stay on that machine.
fn auth_page(state: &AppState, k: &Kit) -> Vec<El> {
    let mut out = vec![note(
        "プロバイダの認証状態。API キーの登録・削除はこの PC のローカルノードに対してのみ行えます（キーがネットワークを流れません）。リモートノードは状態表示のみです。",
        k.c.text_muted,
        k,
    )];
    match &state.node_models {
        Err(error) => out.push(note(
            &format!(
                "{}: {error}",
                if state.node_models_inflight {
                    "読み込み中"
                } else {
                    "読めませんでした"
                }
            ),
            k.c.warning.fg,
            k,
        )),
        Ok((_, providers)) => {
            if providers.is_empty() {
                out.push(note(
                    "プロバイダ情報がありません。pi-node が稼働しているか確認してください。",
                    k.c.text_muted,
                    k,
                ));
            }
            for provider in providers {
                let (tone, state_text) = if provider.auth.configured {
                    (k.c.success.fg, "接続済み".to_owned())
                } else {
                    (k.c.warning.fg, "未接続".to_owned())
                };
                let source = provider
                    .auth
                    .source
                    .clone()
                    .unwrap_or_else(|| "—".to_owned());
                let mut line = row()
                    .key(format!("auth-provider:{}", provider.id))
                    .w_full()
                    .min_h(size::ROW)
                    .gap(space::S3)
                    .center_y()
                    .child(
                        text(provider.name.clone())
                            .font(k.ty.ui)
                            .color(k.c.text_base)
                            .w(180.0)
                            .shrink(),
                    )
                    .child(text(state_text).font(k.ty.small).color(tone))
                    .child(text(source).font(k.ty.small).color(k.c.text_faint));
                // A credential can only be managed on this machine; the
                // remove button appears for every listed provider of the
                // local node's agent dir.
                if provider.auth.configured {
                    let id = provider.id.clone();
                    line = line.child(spacer()).child(
                        Button::new("削除")
                            .variant(ButtonVariant::Ghost)
                            .disabled(!state.ws_ready())
                            .on_press_tx(move |s: &mut AppState, tx| {
                                s.remove_provider_credential(id.clone(), tx)
                            })
                            .build(k),
                    );
                }
                out.push(field(&provider.id, line, k));
            }
        }
    }
    out.push(field(
        "API キーを登録",
        row()
            .w_full()
            .gap(space::S2)
            .center_y()
            .child(
                TextInput::new(&state.auth_provider_input)
                    .placeholder("プロバイダ id（例: opencode-go）")
                    .on_edit(|s: &mut AppState| &mut s.auth_provider_input)
                    .build(k)
                    .key("settings-auth-provider")
                    .grow(1.0),
            )
            .child(
                Button::new("キーを入力して登録…")
                    .variant(ButtonVariant::Neutral)
                    .disabled(!state.ws_ready())
                    .on_press_tx(|s: &mut AppState, tx| s.open_credential_prompt(tx))
                    .build(k),
            ),
        k,
    ));
    out.push(note(
        "登録はキー入力ダイアログを開き、入力したキーを子プロセスの標準入力経由でノードの認証ストアに渡します。キーが保存・表示されることはありません。",
        k.c.text_faint,
        k,
    ));
    out
}

fn display_page(state: &AppState, k: &Kit) -> Vec<El> {
    let silent = state.show_silent;
    let fold = state.settings.fold_steps;
    vec![
        field(
            "ステップの折りたたみ",
            col()
                .gap(space::S1)
                .child(
                    Switch::new(fold)
                        .label("平凡なツール呼び出しが続いたら一行にまとめる")
                        .on_toggle_tx(move |s: &mut AppState, tx| s.set_fold_steps(!fold, tx))
                        .build(k),
                )
                .child(
                    text("チャットと軌跡の両方に効きます。まとめた行は押すと開きます。")
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                ),
            k,
        ),
        field(
            "silent 判定",
            col()
                .gap(space::S1)
                .child(
                    Switch::new(silent)
                        .label("observer の silent 判定を一件ずつ表示する")
                        .on_toggle_tx(move |s: &mut AppState, tx| s.set_show_silent(!silent, tx))
                        .build(k),
                )
                .child(
                    text("オフのときは、続いた silent 判定を一行にまとめます。")
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                ),
            k,
        ),
    ]
}

fn notifications_page(state: &AppState, k: &Kit) -> Vec<El> {
    let notify = state.settings.notify;
    let sound = state.settings.notify_sound;
    vec![
        field(
            "OS 通知",
            col()
                .gap(space::S1)
                .child(
                    Switch::new(notify)
                        .label("人間の判断待ちになったら通知する")
                        .on_toggle(move |s: &mut AppState| s.set_notify(!notify))
                        .build(k),
                )
                .child(
                    text("ウィンドウが前面にあるときは通知しません。通知を押すと、そのセッションを開きます。")
                        .font(k.ty.small)
                        .color(k.c.text_faint)
                        .wrap_anywhere(),
                ),
            k,
        ),
        field(
            "通知音",
            Switch::new(sound)
                .label("通知と一緒に音を鳴らす")
                .disabled(!notify)
                .on_toggle(move |s: &mut AppState| s.set_notify_sound(!sound))
                .build(k),
            k,
        ),
    ]
}

fn about_page(state: &AppState, k: &Kit) -> Vec<El> {
    let hub = match &state.hub_info {
        Ok(info) => format!("v{}", info.version),
        Err(reason) => reason.clone(),
    };
    let path = |path: Option<std::path::PathBuf>| {
        path.map(|path| path.display().to_string())
            .unwrap_or_else(|| "—".to_owned())
    };
    vec![
        field(
            "GUI",
            mono(&format!("v{}", env!("CARGO_PKG_VERSION")), k),
            k,
        ),
        field("Hub", mono(&hub, k), k),
        field(
            "設定ファイル",
            mono(&path(crate::config::settings_path()), k),
            k,
        ),
        field(
            "読み込み順",
            text("起動オプション > 環境変数 > ~/.pi-nest/runtime-env.json > この設定画面")
                .font(k.ty.small)
                .color(k.c.text_muted)
                .wrap_anywhere(),
            k,
        ),
    ]
}

/// One labelled setting: the label in a fixed column, the control after it.
fn field(label: &str, control: El, k: &Kit) -> El {
    row()
        .w_full()
        .min_h(size::ROW)
        .gap(space::S4)
        .center_y()
        .child(
            text(label)
                .font(k.ty.small)
                .color(k.c.text_muted)
                .w(FIELD_KEY)
                .shrink(),
        )
        .child(
            col()
                .grow(1.0)
                .shrink()
                .min_w(0.0)
                .child(control.max_w(f32::MAX)),
        )
}

/// Where a value shown above came from, under its field.
fn source_note(source: Source, k: &Kit) -> El {
    let text_ = match source {
        Source::Saved | Source::Default => format!("読み込み元: {}", source.label()),
        other => format!(
            "読み込み元: {}（ここで保存しても、次の起動ではこちらが優先されます）",
            other.label()
        ),
    };
    col()
        .w_full()
        .pl(FIELD_KEY + space::S4)
        .mt(-space::S2)
        .child(
            text(text_)
                .font(k.ty.small)
                .color(k.c.text_faint)
                .w_full()
                .wrap_anywhere(),
        )
}

fn note(message: &str, ink: rune::Color, k: &Kit) -> El {
    text(message)
        .font(k.ty.small)
        .color(ink)
        .w_full()
        .wrap_anywhere()
}

fn mono(value: &str, k: &Kit) -> El {
    text(value)
        .font(k.ty.mono)
        .color(k.c.text_base)
        .selectable(true)
        .wrap_anywhere()
}

/// The dialog header's own inset, which the body keeps so its edges line up.
const DIALOG_PAD: f32 = space::S5;

pub fn evidence(_state: &AppState, evidence: &EvidenceDetail, k: &Kit, layer: &mut Vec<El>) {
    let body = col()
        .w_full()
        .px(DIALOG_PAD)
        .pb(DIALOG_PAD)
        .gap(space::S3)
        .child(
            text(&evidence.event_id)
                .font(k.ty.mono)
                .color(k.c.text_muted)
                .selectable(true),
        )
        .child(
            text(&evidence.quote)
                .font(k.ty.body)
                .color(k.c.text_base)
                .selectable(true)
                .w_full(),
        );
    rune_kit::Dialog::new("evidence", "根拠イベント")
        .width(620.0)
        .fit()
        .open(true)
        .child(body)
        .on_close(|s: &mut AppState| s.evidence = None)
        .build(k, layer);
}
