//! The dialogs: settings and looking at one quoted event.
//!
//! They are few and each answers one question, so they live together.

use rune::{El, ScrollSpec, col, row, spacer, text};
use rune_kit::{Button, ButtonVariant, Combobox, ComboboxOption, Kit, Progress, Switch, TextInput};

use crate::app::{AppState, Connection, SettingsSection};
use crate::config::Source;
use crate::model::{NodeModelsState, NodeProviderInfo};
use crate::tokens::{radius, size, space};

/// Settings, as a dialog over the window: the sections on the left, the one
/// chosen on the right. A new setting joins a section; a new kind of setting
/// adds one to the list, and the page stays one section tall.
pub fn settings(state: &AppState, k: &Kit, layer: &mut Vec<El>) {
    let mut nav = col()
        .key("settings-nav")
        .w(SETTINGS_NAV)
        .min_w(SETTINGS_NAV)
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

    // Popovers a page opens sit over the settings dialog, so they join the
    // layer after it.
    let mut popovers = Vec::new();
    let page = match state.settings_section {
        SettingsSection::Connection => connection_page(state, k),
        SettingsSection::LocalNode => local_node_page(state, k),
        SettingsSection::Models => models_page(state, k, &mut popovers),
        SettingsSection::Sidecar => sidecar_page(state, k),
        SettingsSection::Definitions => definitions_page(state, k),
        SettingsSection::SessionMonitor => session_monitor_page(state, k),
        SettingsSection::Auth => auth_page(state, k, &mut popovers),
        SettingsSection::Display => display_page(state, k),
        SettingsSection::Voice => voice_page(state, k),
        SettingsSection::Notifications => notifications_page(state, k),
        SettingsSection::About => about_page(state, k),
    };
    // The padding belongs to the scrolled content, not the viewport: a page
    // scrolled to its end keeps the same 16 below its last line as above its
    // title, instead of ending flush on the dialog's edge.
    let mut content = col()
        .w_full()
        .padding(space::S5)
        .gap(space::S4)
        .child(
            text(state.settings_section.title())
                .font(k.ty.ui_medium)
                .color(k.c.text_base),
        )
        .children(page);
    if let Some(error) = &state.settings_error {
        content = content.child(note(
            &format!("設定を保存できませんでした: {error}"),
            k.c.danger.fg,
            k,
        ));
    }
    let page = col()
        .key("settings-page")
        .grow(1.0)
        .min_w(0.0)
        .h_full()
        .scroll(ScrollSpec::default())
        .child(content);

    // The body is 440 tall where the window has the room and shorter where
    // it does not: the dialog stays inside the window and the page scrolls.
    let body = row()
        .key("settings-body")
        .w_full()
        .h(SETTINGS_HEIGHT)
        .shrink()
        .min_h(0.0)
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
    layer.extend(popovers);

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
                        .width(None)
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

/// A settings combobox's trigger: the value column of a dialog at its drawn
/// width. The field lays it out at most this wide and narrower when the
/// dialog is.
const COMBO_WIDTH: f32 = SETTINGS_WIDTH - SETTINGS_NAV - FIELD_KEY - space::S5 * 2.0 - space::S4;

/// The voice model rows' choice column: as wide as its widest label (使用中).
const VOICE_CHOICE: f32 = 64.0;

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
                .width(None)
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
                .width(None)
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

fn definitions_page(state: &AppState, k: &Kit) -> Vec<El> {
    let mut out = vec![
        note(
            "Hub に保存したスキルと MCP サーバーの定義は、すべてのノードに配布されます。ノードは起動時と変更時に同期します。",
            k.c.text_muted,
            k,
        ),
    ];
    if let Some(error) = &state.definitions.error {
        out.push(note(error, k.c.danger.fg, k));
    }
    if let Some(notice) = &state.definitions.notice {
        out.push(note(notice, k.c.text_muted, k));
    }
    out.push(
        row().w_full().gap(space::S2).child(
            Button::new("一覧を更新")
                .variant(ButtonVariant::Outline)
                .disabled(state.definitions.loading)
                .on_press(|s: &mut AppState| s.request_definitions())
                .build(k)
                .key("definitions-refresh"),
        ),
    );
    out.push(
        row().w_full().gap(space::S2).child(
            Button::new("フォルダからスキルを追加")
                .variant(ButtonVariant::Outline)
                .on_press_tx(|s: &mut AppState, tx| s.pick_skill_folder(tx))
                .build(k)
                .key("definitions-upload-skill"),
        ),
    );
    out.push(
        text("スキル")
            .font(k.ty.ui_medium)
            .color(k.c.text_base),
    );
    if state.definitions.skills.is_empty() {
        out.push(note(
            if state.definitions.loaded {
                "スキルはまだありません"
            } else {
                "一覧を取得してください"
            },
            k.c.text_faint,
            k,
        ));
    }
    for skill in &state.definitions.skills {
        let id = skill.id.clone();
        let mut row_el = row().w_full().gap(space::S2).items_start();
        row_el = row_el.child(
            text(format!("{} — {}", skill.name, skill.description))
                .font(k.ty.small)
                .color(k.c.text_base)
                .grow(1.0)
                .min_w(0.0)
                .wrap_anywhere(),
        );
        row_el = row_el.child(
            text(format!("v{} / {} / ファイル{}", skill.version, skill.source, skill.files))
                .font(k.ty.small)
                .color(k.c.text_faint),
        );
        row_el = row_el.child(
            Button::new("削除")
                .variant(ButtonVariant::Outline)
                .on_press(move |s: &mut AppState| s.delete_definition("skills", &id))
                .build(k)
                .key(format!("definition-delete:skills:{}", skill.id)),
        );
        out.push(row_el);
    }
    out.push(
        text("MCP サーバー")
            .font(k.ty.ui_medium)
            .color(k.c.text_base),
    );
    if state.definitions.mcp_servers.is_empty() {
        out.push(note(
            if state.definitions.loaded {
                "MCP サーバーはまだありません"
            } else {
                "一覧を取得してください"
            },
            k.c.text_faint,
            k,
        ));
    }
    for server in &state.definitions.mcp_servers {
        let id = server.id.clone();
        let target = if server.url.is_empty() {
            server.command.join(" ")
        } else {
            server.url.clone()
        };
        let mut row_el = row().w_full().gap(space::S2).items_start();
        row_el = row_el.child(
            text(format!("{} — {}", server.name, target))
                .font(k.ty.small)
                .color(k.c.text_base)
                .grow(1.0)
                .min_w(0.0)
                .wrap_anywhere(),
        );
        row_el = row_el.child(
            text(format!("v{} / ファイル{}", server.version, server.files))
                .font(k.ty.small)
                .color(k.c.text_faint),
        );
        row_el = row_el.child(
            Button::new("削除")
                .variant(ButtonVariant::Outline)
                .on_press(move |s: &mut AppState| s.delete_definition("mcp-servers", &id))
                .build(k)
                .key(format!("definition-delete:mcp-servers:{}", server.id)),
        );
        out.push(row_el);
    }
    out.push(
        text("定義を追加・置き換え")
            .font(k.ty.ui_medium)
            .color(k.c.text_base),
    );
    out.push(
        TextInput::new(&state.definition_id_input)
            .width(None)
            .placeholder("ID（英数字の短い名前）")
            .on_edit(|s: &mut AppState| &mut s.definition_id_input)
            .build(k)
            .key("definition-id")
            .w_full(),
    );
    out.push(
        TextInput::new(&state.definition_json_input)
            .width(None)
            .placeholder("定義の JSON を貼り付け")
            .on_edit(|s: &mut AppState| &mut s.definition_json_input)
            .build(k)
            .key("definition-json")
            .w_full(),
    );
    out.push(note(
        "スキル: {\"name\":\"…\",\"description\":\"…\",\"source\":\"command\",\"install_command\":\"…\",\"files\":[]}。フォルダ登録は source を folder にし files に path と content_base64 を並べます。MCP: {\"name\":\"…\",\"command\":[\"…\"],\"env\":{},\"headers\":{},\"files\":[]}。",
        k.c.text_faint,
        k,
    ));
    out.push(
        row()
            .gap(space::S2)
            .child(
                Button::new("スキルとして保存")
                    .variant(ButtonVariant::Contrast)
                    .on_press(|s: &mut AppState| s.save_definition("skills"))
                    .build(k)
                    .key("definition-save:skills"),
            )
            .child(
                Button::new("MCP として保存")
                    .variant(ButtonVariant::Contrast)
                    .on_press(|s: &mut AppState| s.save_definition("mcp-servers"))
                    .build(k)
                    .key("definition-save:mcp-servers"),
            ),
    );
    out
}

fn sidecar_page(state: &AppState, k: &Kit) -> Vec<El> {
    let loading = state.sidecar.loading;
    let mut out = vec![note(
        "CLIProxyAPI はサブスクリプションのモデルを使うための任意のサイドカーです。ノードがインストール、起動、更新と認証情報の管理を行います。",
        k.c.text_muted,
        k,
    )];
    if let Some(error) = &state.sidecar.error {
        out.push(note(error, k.c.danger.fg, k));
    }
    if let Some(notice) = &state.sidecar.notice {
        out.push(note(notice, k.c.text_muted, k));
    }
    if let Some(status) = &state.sidecar.status {
        let version = if status.version.is_empty() {
            "未インストール".to_owned()
        } else {
            status.version.clone()
        };
        out.push(field("バージョン", mono(&version, k), k));
        out.push(field(
            "状態",
            text(if status.running { "稼働中" } else { "停止" })
                .font(k.ty.small)
                .color(if status.running {
                    k.c.text_base
                } else {
                    k.c.text_muted
                }),
            k,
        ));
        if !status.latest.is_empty() {
            let latest = if status.update_available {
                format!("新しいバージョン {} が利用可能です", status.latest)
            } else {
                "最新です".to_owned()
            };
            out.push(field(
                "更新",
                text(latest)
                    .font(k.ty.small)
                    .color(if status.update_available {
                        k.c.warning.fg
                    } else {
                        k.c.text_muted
                    }),
                k,
            ));
        }
    } else if loading {
        out.push(note("状態を確認しています…", k.c.text_muted, k));
    }
    let installed = state
        .sidecar
        .status
        .as_ref()
        .map(|status| status.installed)
        .unwrap_or(false);
    let update_available = state
        .sidecar
        .status
        .as_ref()
        .map(|status| status.update_available)
        .unwrap_or(false);
    let controls = row()
        .gap(space::S2)
        .child(
            Button::new("状態を確認")
                .variant(ButtonVariant::Outline)
                .disabled(loading)
                .on_press(|s: &mut AppState| s.request_sidecar_status())
                .build(k)
                .key("sidecar-check"),
        )
        .child(
            Button::new("インストール")
                .variant(ButtonVariant::Outline)
                .disabled(loading || installed)
                .on_press(|s: &mut AppState| s.install_sidecar())
                .build(k)
                .key("sidecar-install"),
        )
        .child(
            Button::new("更新を適用")
                .variant(ButtonVariant::Contrast)
                .disabled(loading || !update_available)
                .on_press(|s: &mut AppState| s.update_sidecar())
                .build(k)
                .key("sidecar-update"),
        );
    out.push(field("操作", controls, k));
    out.push(note(
        "更新の確認はノード起動時にも行われます。適用はここから明示的に行います。",
        k.c.text_faint,
        k,
    ));

    let mut login = col().w_full().gap(space::S2);
    if let Some(url) = &state.sidecar.oauth_url {
        let url_for_open = url.clone();
        login = login.child(mono(url, k));
        login = login.child(
            row().gap(space::S2).child(
                Button::new("ブラウザで開く")
                    .variant(ButtonVariant::Outline)
                    .on_press(move |s: &mut AppState| {
                        if let Err(error) = crate::sidecar::open_external(&url_for_open) {
                            s.sidecar.error = Some(format!("ブラウザを開けませんでした: {error}"));
                        }
                    })
                    .build(k)
                    .key("sidecar-oauth-open"),
            ),
        );
        login = login.child(
            TextInput::new(&state.sidecar_redirect_input)
                .width(None)
                .placeholder("ブラウザで遷移した先の URL")
                .on_edit(|s: &mut AppState| &mut s.sidecar_redirect_input)
                .on_submit(|s: &mut AppState, _tx| s.submit_sidecar_redirect())
                .build(k)
                .key("sidecar-oauth-redirect")
                .w_full(),
        );
        login = login.child(
            row()
                .gap(space::S2)
                .child(
                    Button::new("この URL を送る")
                        .variant(ButtonVariant::Contrast)
                        .on_press(|s: &mut AppState| s.submit_sidecar_redirect())
                        .build(k)
                        .key("sidecar-oauth-submit"),
                )
                .child(
                    Button::new("状態を確認")
                        .variant(ButtonVariant::Outline)
                        .on_press(|s: &mut AppState| s.poll_sidecar_oauth())
                        .build(k)
                        .key("sidecar-oauth-poll"),
                )
                .child(
                    Button::new("キャンセル")
                        .variant(ButtonVariant::Outline)
                        .on_press(|s: &mut AppState| s.cancel_sidecar_oauth())
                        .build(k)
                        .key("sidecar-oauth-cancel"),
                ),
        );
    } else {
        login = login.child(
            row().gap(space::S2).child(
                Button::new("Codex でログイン")
                    .variant(ButtonVariant::Outline)
                    .disabled(state.sidecar.oauth_busy)
                    .on_press(|s: &mut AppState| s.start_sidecar_oauth())
                    .build(k)
                    .key("sidecar-oauth-start"),
            ),
        );
    }
    if let Some(message) = &state.sidecar.oauth_message {
        login = login.child(note(message, k.c.text_muted, k));
    }
    out.push(field("サブスクリプション", login, k));
    out.push(note(
        "CLIProxyAPI の通常の OAuth を使います。トークンはサイドカーに保存され、GUI には渡りません。",
        k.c.text_faint,
        k,
    ));
    out
}

fn local_node_page(state: &AppState, k: &Kit) -> Vec<El> {
    let enabled = state.settings.local_node;
    let mut out = vec![
        note(
            "この PC のローカルノードをアプリが起動し、落ちたら再起動します。オフにすると、この PC はセッションを実行しません。",
            k.c.text_muted,
            k,
        ),
        field(
            "起動する",
            Switch::new(enabled)
                .label("ローカルノード")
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
            text(state.local_node_id())
                .font(k.ty.mono)
                .color(k.c.text_base),
            k,
        ),
    ];
    out.push(note(
        "承認モードや guard の設定を変えると、ローカルノードは再起動します。",
        k.c.text_faint,
        k,
    ));
    let approval_mode = state
        .startup
        .approval_mode
        .as_deref()
        .unwrap_or("auto_safe");
    let mut approval_modes = row().gap(space::S2);
    for (value, label) in [
        ("auto_safe", "auto_safe（安全な操作を自動承認）"),
        ("supervised", "supervised（すべて確認）"),
        ("allow_all", "allow_all（自動許可）"),
    ] {
        let on = approval_mode == value;
        approval_modes = approval_modes.child(
            Button::new(label)
                .variant(if on {
                    ButtonVariant::Contrast
                } else {
                    ButtonVariant::Outline
                })
                .on_press(move |s: &mut AppState| s.set_approval_mode(value.to_owned()))
                .build(k)
                .key(format!("approval-mode:{value}")),
        );
    }
    out.push(field("承認モード", approval_modes, k));
    out.push(field(
        "guard 許可",
        col()
            .gap(space::S1)
            .child(
                TextInput::new(&state.guard_allow_input)
                    .width(None)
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

/// The local node's default model. The node's agent settings file is the one
/// source; a choice writes it through `nodes.set_defaults`, so it needs
/// no restart and applies to the next session anywhere. The choices are the
/// models the node can run right now, from every provider with a credential.
fn models_page(state: &AppState, k: &Kit, layer: &mut Vec<El>) -> Vec<El> {
    let mut out = vec![note(
        "新しいセッションの既定モデル。セッションごとの変更はチャット画面のモデル欄から行えます（そのセッションにだけ効きます）。",
        k.c.text_muted,
        k,
    )];
    // The local node is the one this screen edits; a remote node's defaults
    // are edited on that machine.
    let node_id = state.local_node_id();
    let online = state.nodes.iter().any(|n| n.node_id == node_id && n.online);
    if !online {
        out.push(note(
            &format!("ローカルノード ({node_id}) が接続されていません。接続後に変更できます。"),
            k.c.warning.fg,
            k,
        ));
    }
    out.push(listing_status(state, &node_id, k));
    let Some(NodeModelsState::Loaded(listing)) = state.node_models_of(&node_id) else {
        return out;
    };
    if listing.models.is_empty() {
        out.push(note(
            "使えるモデルがありません。「プロバイダ認証」でプロバイダの API キーを登録してください。",
            k.c.warning.fg,
            k,
        ));
        return out;
    }
    let options: Vec<ComboboxOption> = listing
        .models
        .iter()
        .map(|model| {
            let mut option = ComboboxOption::new(
                format!("{}/{}", model.provider, model.id),
                model.name.clone(),
            );
            option.detail = format!("{}/{}", model.provider, model.id);
            option
        })
        .collect();
    let current = listing.default_reference();
    let combo = Combobox::new(
        "settings-default-model",
        &state.defaults_model_combo,
        &options,
        |s: &mut AppState| &mut s.defaults_model_combo,
    )
    .label("既定モデル")
    .placeholder("モデルを選択")
    .search_placeholder("モデル名・プロバイダで検索")
    .empty_message("一致するモデルがありません")
    .current(current.as_deref())
    .width(COMBO_WIDTH)
    .max_height(280.0)
    .disabled(!state.ws_ready() || !online)
    .on_choose(|s: &mut AppState, id: &str, _tx| s.choose_default_model(id.to_owned()))
    .build(k, layer);
    out.push(field("既定モデル", combo, k));
    if current.is_none() {
        out.push(note(
            "既定モデルが未設定です。選ぶまで新しいセッションは Pi の既定で始まります。",
            k.c.text_faint,
            k,
        ));
    }
    out
}

fn session_monitor_page(state: &AppState, k: &Kit) -> Vec<El> {
    let kind = state.settings.session_monitor_type;
    let enabled = state.settings.session_monitor_enabled;
    let key_saved = !state.session_monitor_key(kind).trim().is_empty();
    let mut out = vec![note(
        "ローカルノードが実行するセッション監視の設定です。監視を有効にすると、選んだモデルタイプの接続先へ問い合わせます。",
        k.c.text_muted,
        k,
    )];
    if let Some(warning) = &state.session_monitor_key_warning {
        out.push(note(warning, k.c.warning.fg, k));
    }
    out.push(field(
        "監視",
        Switch::new(enabled)
            .label("セッション監視を有効にする")
            .on_toggle(move |s: &mut AppState| s.set_session_monitor_enabled(!enabled))
            .build(k),
        k,
    ));
    let mut types = row().gap(space::S2);
    for value in [
        crate::config::SessionMonitorType::Llm,
        crate::config::SessionMonitorType::Decision,
    ] {
        let on = kind == value;
        types = types.child(
            Button::new(value.label())
                .variant(if on {
                    ButtonVariant::Contrast
                } else {
                    ButtonVariant::Outline
                })
                .on_press(move |s: &mut AppState| s.set_session_monitor_type(value))
                .build(k)
                .key(format!("session-monitor-type:{}", value.env_value())),
        );
    }
    out.push(field("モデルタイプ", types, k));
    out.push(field(
        "ベース URL",
        TextInput::new(&state.session_monitor_url_input)
            .width(None)
            .placeholder("https://api.example.com/v1")
            .on_edit(|s: &mut AppState| &mut s.session_monitor_url_input)
            .on_submit(|s: &mut AppState, _tx| s.apply_session_monitor_config())
            .build(k)
            .key("settings-session-monitor-base-url"),
        k,
    ));
    out.push(field(
        "モデル ID",
        TextInput::new(&state.session_monitor_model_input)
            .width(None)
            .placeholder("モデル ID を入力")
            .on_edit(|s: &mut AppState| &mut s.session_monitor_model_input)
            .on_submit(|s: &mut AppState, _tx| s.apply_session_monitor_config())
            .build(k)
            .key("settings-session-monitor-model"),
        k,
    ));
    out.push(
        row().w_full().justify_end().child(
            Button::new("URL とモデルを保存")
                .variant(ButtonVariant::Neutral)
                .on_press(|s: &mut AppState| s.apply_session_monitor_config())
                .build(k)
                .key("settings-session-monitor-apply"),
        ),
    );
    let key_state = if key_saved {
        "保存済み（OS の資格情報ストア）"
    } else {
        "未設定"
    };
    out.push(field(
        "API キー",
        col()
            .w_full()
            .gap(space::S2)
            .child(
                TextInput::new(&state.session_monitor_key_input)
                    .width(None)
                    .placeholder("API キーを入力")
                    .secure()
                    .on_edit(|s: &mut AppState| &mut s.session_monitor_key_input)
                    .on_submit(|s: &mut AppState, _tx| s.save_session_monitor_key())
                    .build(k)
                    .key("settings-session-monitor-key"),
            )
            .child(
                row()
                    .w_full()
                    .gap(space::S2)
                    .center_y()
                    .child(text(key_state).font(k.ty.small).color(k.c.text_muted))
                    .child(spacer())
                    .child(
                        Button::new("キーを保存")
                            .variant(ButtonVariant::Neutral)
                            .on_press(|s: &mut AppState| s.save_session_monitor_key())
                            .build(k)
                            .key("settings-session-monitor-key-save"),
                    )
                    .child(
                        Button::new("キーを削除")
                            .variant(ButtonVariant::Ghost)
                            .on_press(|s: &mut AppState| s.forget_session_monitor_key())
                            .build(k)
                            .key("settings-session-monitor-key-delete"),
                    ),
            ),
        k,
    ));
    out.push(note(
        "API キーは OS の資格情報ストアに保存し、設定ファイルには書きません。画面には保存済みかどうかだけを表示します。監視を有効にしたままキーを削除すると、監視は無効になります。",
        k.c.text_faint,
        k,
    ));
    out.push(note(
        "変更はローカルノードの再起動で反映されます。実行中のセッションがあるときは、再起動の確認を表示します。",
        k.c.text_faint,
        k,
    ));
    out
}

/// Provider credentials. Every provider the local node knows is listed, so a
/// key can be set for any of them, not only for ones already in use. The key
/// itself is typed on this machine and stored by the node's own auth storage;
/// the GUI never holds it after the call. A remote node's credentials stay on
/// that machine.
fn auth_page(state: &AppState, k: &Kit, layer: &mut Vec<El>) -> Vec<El> {
    let mut out = vec![note(
        "プロバイダの認証状態。API キーの登録・削除はこの PC のローカルノードに対してのみ行えます（キーがネットワークを流れません）。",
        k.c.text_muted,
        k,
    )];
    let node_id = state.local_node_id();
    out.push(listing_status(state, &node_id, k));
    let Some(NodeModelsState::Loaded(listing)) = state.node_models_of(&node_id) else {
        return out;
    };

    let configured: Vec<&NodeProviderInfo> = listing
        .providers
        .iter()
        .filter(|provider| provider.auth.configured)
        .collect();
    if configured.is_empty() {
        out.push(note(
            "接続済みのプロバイダはまだありません。",
            k.c.text_faint,
            k,
        ));
    }
    for provider in configured {
        let models = listing
            .models
            .iter()
            .filter(|model| model.provider == provider.id)
            .count();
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
            .flex_wrap()
            .child(text("接続済み").font(k.ty.small).color(k.c.success.fg))
            .child(
                text(format!("{models} モデル · {source}"))
                    .font(k.ty.small)
                    .color(k.c.text_faint),
            )
            .child(spacer());
        if provider.accepts_api_key() {
            let id = provider.id.clone();
            line = line.child(
                Button::new("キーを更新…")
                    .variant(ButtonVariant::Ghost)
                    .on_press(move |s: &mut AppState| s.open_credential_prompt(id.clone()))
                    .build(k),
            );
        }
        // Only a stored key can be removed here; an environment variable or
        // other ambient source belongs to whoever set it.
        if provider.auth.source.as_deref() == Some("stored") {
            let id = provider.id.clone();
            line = line.child(
                Button::new("削除")
                    .variant(ButtonVariant::Ghost)
                    .disabled(!state.ws_ready())
                    .on_press_tx(move |s: &mut AppState, tx| {
                        s.remove_provider_credential(id.clone(), tx)
                    })
                    .build(k),
            );
        }
        out.push(field(&provider.name, line, k));
    }

    // Providers a key can be added for: those whose login takes an API key.
    // OAuth-only providers need pi's own interactive login.
    let options: Vec<ComboboxOption> = listing
        .providers
        .iter()
        .filter(|provider| provider.accepts_api_key())
        .map(|provider| {
            let mut option = ComboboxOption::new(provider.id.clone(), provider.name.clone());
            option.detail = if provider.auth.configured {
                format!("{} · 接続済み", provider.id)
            } else {
                provider.id.clone()
            };
            option
        })
        .collect();
    let combo = Combobox::new(
        "settings-auth-provider",
        &state.auth_provider_combo,
        &options,
        |s: &mut AppState| &mut s.auth_provider_combo,
    )
    .label("プロバイダ")
    .placeholder("プロバイダを選んでキーを登録…")
    .search_placeholder("プロバイダ名で検索")
    .empty_message("一致するプロバイダがありません")
    .width(COMBO_WIDTH)
    .max_height(280.0)
    .on_choose(|s: &mut AppState, id: &str, _tx| s.open_credential_prompt(id.to_owned()))
    .build(k, layer);
    out.push(field("API キーを登録", combo, k));
    out.push(note(
        "選ぶとキー入力ダイアログが開き、入力したキーは子プロセスの標準入力経由でノードの認証ストアに渡ります。OAuth ログインだけのプロバイダは pi 本体のログインを使ってください。",
        k.c.text_faint,
        k,
    ));
    out
}

/// Where the local node's listing stands, with a way to read it again.
fn listing_status(state: &AppState, node_id: &str, k: &Kit) -> El {
    let models = state.node_models_of(node_id);
    // The one status line the listing states, or what a loaded listing holds.
    let (message, ink) = match models.as_ref().and_then(|m| m.status_line()) {
        Some(status) if matches!(models, Some(NodeModelsState::Failed(_))) => {
            (status, k.c.warning.fg)
        }
        Some(status) => (status, k.c.text_muted),
        None => match models.as_ref().and_then(|m| m.loaded()) {
            Some(listing) => (
                format!(
                    "{} 個のモデルが利用可能 · 接続済みプロバイダ {}",
                    listing.models.len(),
                    listing
                        .providers
                        .iter()
                        .filter(|provider| provider.auth.configured)
                        .count()
                ),
                k.c.text_muted,
            ),
            None => ("未取得".to_owned(), k.c.text_muted),
        },
    };
    let node_id = node_id.to_owned();
    field(
        "読み込み",
        row()
            .w_full()
            .gap(space::S2)
            .center_y()
            .child(
                text(message)
                    .font(k.ty.small)
                    .color(ink)
                    .grow(1.0)
                    .shrink()
                    .min_w(0.0)
                    .wrap_anywhere(),
            )
            .child(
                Button::new("再読込")
                    .variant(ButtonVariant::Outline)
                    .disabled(!state.ws_ready())
                    .on_press(move |s: &mut AppState| s.request_node_models(node_id.clone()))
                    .build(k),
            ),
        k,
    )
}

fn display_page(state: &AppState, k: &Kit) -> Vec<El> {
    let fold = state.settings.fold_steps;
    vec![field(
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
    )]
}

fn voice_page(state: &AppState, k: &Kit) -> Vec<El> {
    let enabled = state.settings.voice_enabled;
    let engine = state.settings.voice_engine;
    let mut out = vec![note(
        "コンポーザーのマイクを押して話し、もう一度押すと停止します。停止後に文字起こしし、カーソル位置へ挿入します。",
        k.c.text_muted,
        k,
    )];
    if let Some(error) = &state.voice_ui.error {
        out.push(note(error, k.c.danger.fg, k));
    }
    if let Some(warning) = &state.voice_key_warning {
        out.push(note(warning, k.c.warning.fg, k));
    }
    if let Some(notice) = &state.voice_ui.notice {
        out.push(note(notice, k.c.text_muted, k));
    }
    out.push(field(
        "マイク",
        Switch::new(enabled)
            .label("コンポーザーにマイクを表示する")
            .on_toggle(move |s: &mut AppState| s.set_voice_enabled(!enabled))
            .build(k),
        k,
    ));

    let mut engines = row().gap(space::S2);
    for value in [
        crate::config::VoiceEngine::Local,
        crate::config::VoiceEngine::Cloud,
    ] {
        let on = engine == value;
        engines = engines.child(
            Button::new(value.label())
                .variant(if on {
                    ButtonVariant::Contrast
                } else {
                    ButtonVariant::Outline
                })
                .on_press(move |s: &mut AppState| s.set_voice_engine(value))
                .build(k)
                .key(format!("voice-engine:{}", value.label())),
        );
    }
    out.push(field("認識エンジン", engines, k));

    match engine {
        crate::config::VoiceEngine::Local => {
            let selected_available = crate::voice::model(&state.settings.voice_local_model)
                .is_none_or(crate::voice::available);
            if !selected_available {
                out.push(note(
                    "選択中のモデルはこの環境では使えません。別のモデルを選んでください。",
                    k.c.warning.fg,
                    k,
                ));
            }
            local_voice_models(state, k, &mut out);
        }
        crate::config::VoiceEngine::Cloud => cloud_voice(state, k, &mut out),
    }

    out.push(field(
        "言語",
        row()
            .w_full()
            .gap(space::S2)
            .center_y()
            .child(
                TextInput::new(&state.voice_language_input)
                    .width(None)
                    .placeholder("ja / en / 空で自動")
                    .on_edit(|s: &mut AppState| &mut s.voice_language_input)
                    .on_submit(|s: &mut AppState, _tx| s.apply_voice_language())
                    .build(k)
                    .key("settings-voice-language")
                    .grow(1.0),
            )
            .child(
                Button::new("適用")
                    .variant(ButtonVariant::Neutral)
                    .on_press(|s: &mut AppState| s.apply_voice_language())
                    .build(k),
            ),
        k,
    ));

    out
}

fn local_voice_models(state: &AppState, k: &Kit, out: &mut Vec<El>) {
    let installed = crate::voice::runtime_installed();
    let busy = state.voice_ui.status.busy();
    let selected_transcribe = crate::voice::model(&state.settings.voice_local_model)
        .is_some_and(|model| model.kind == crate::voice::LocalKind::Transcribe);
    let mut runtime = row().w_full().gap(space::S2).center_y().child(
        text(if installed {
            "導入済み（transcribe.cpp）".to_owned()
        } else {
            format!(
                "未導入。最初のダウンロードで {} を取得します",
                crate::voice::size_text(crate::voice::runtime_size())
            )
        })
        .font(k.ty.small)
        .color(k.c.text_muted)
        .grow(1.0)
        .min_w(0.0)
        .wrap_anywhere(),
    );
    if !installed && selected_transcribe {
        runtime = runtime.child(
            Button::new("準備")
                .variant(ButtonVariant::Outline)
                .disabled(busy)
                .on_press(|s: &mut AppState| {
                    s.prepare_voice_model(s.settings.voice_local_model.clone())
                })
                .build(k),
        );
    }
    out.push(field("GGUF ランタイム", runtime, k));
    if let Some(progress) = state.voice_ui.downloads.get("transcribe-runtime") {
        let label = match progress.total {
            Some(total) if total > 0 => format!(
                "ランタイムをダウンロード中 {} / {}",
                crate::voice::size_text(progress.received),
                crate::voice::size_text(total)
            ),
            _ => "ランタイムを準備中…".to_owned(),
        };
        // Under the runtime's value: indented by the label column only.
        out.push(
            row().w_full().pl(FIELD_KEY + space::S4).child(
                Progress::new(state.voice_ui.progress("transcribe-runtime"))
                    .label(label)
                    .build(k)
                    .grow(1.0),
            ),
        );
    }
    if let Some(selected) = crate::voice::model(&state.settings.voice_local_model)
        && !crate::voice::available(selected)
    {
        out.push(note(
            &format!(
                "現在の設定 {} はこの環境では使えません。下のモデルから選び直してください。",
                selected.name
            ),
            k.c.warning.fg,
            k,
        ));
    }
    for model in crate::voice::LOCAL_MODELS
        .iter()
        .filter(|model| crate::voice::available(model))
    {
        out.push(voice_model_row(state, model, k));
    }
    out.push(note(
        &format!("モデルの保存先: {}", crate::config::voice_dir().display()),
        k.c.text_faint,
        k,
    ));
    out.push(note(
        "Phonon-2.5 は macOS (Apple Silicon) のみです。初回は uv と Fermion (MLX) をこのアプリ専用の環境に導入するため、数分かかります。",
        k.c.text_faint,
        k,
    ));
}

fn voice_model_row(state: &AppState, model: &'static crate::voice::LocalModel, k: &Kit) -> El {
    let selected = state.settings.voice_local_model == model.id;
    let installed = crate::voice::installed(model);
    let progress = state.voice_ui.downloads.get(model.id);
    let setup = state.voice_ui.setup.get(model.id);
    let busy = state.voice_ui.status.busy();
    let select_id = model.id.to_owned();
    let prepare_id = model.id.to_owned();
    let delete_id = model.id.to_owned();
    let select = if selected {
        Button::new("使用中")
            .variant(ButtonVariant::Ghost)
            .disabled(true)
            .build(k)
    } else {
        Button::new("選択")
            .variant(ButtonVariant::Neutral)
            .on_press(move |s: &mut AppState| s.set_voice_local_model(select_id.clone()))
            .build(k)
    };
    // Every row holds its choice button in one column of one width, so the
    // model names start on one line whether the row says 選択 or 使用中.
    let row = row()
        .key(format!("voice-model:{}", model.id))
        .w_full()
        .padding(space::S3)
        .gap(space::S3)
        .center_y()
        .radius(radius::R1)
        .fill(if selected { k.c.pressed } else { k.c.layer_01 })
        .border(size::HAIRLINE, k.c.border_base)
        .hover_fill(if selected { k.c.pressed } else { k.c.hover })
        .child(
            row()
                .w(VOICE_CHOICE)
                .min_w(VOICE_CHOICE)
                .justify_center()
                .child(select),
        )
        .child(
            col()
                .gap(0.0)
                .min_w(0.0)
                .grow(1.0)
                .child(
                    text(model.name)
                        .font(k.ty.ui_medium)
                        .color(k.c.text_base)
                        .wrap_anywhere(),
                )
                .child(
                    text(format!(
                        "{} · {}",
                        model.note,
                        crate::voice::size_text(model.size)
                    ))
                    .font(k.ty.small)
                    .color(k.c.text_muted)
                    .wrap_anywhere(),
                ),
        )
        .child(if installed {
            text("導入済み").font(k.ty.small).color(k.c.success.fg)
        } else {
            text("未導入").font(k.ty.small).color(k.c.text_faint)
        })
        .child(if installed {
            Button::new("削除")
                .variant(ButtonVariant::Ghost)
                .disabled(busy)
                .on_press(move |s: &mut AppState| s.delete_voice_model(delete_id.clone()))
                .build(k)
        } else {
            Button::new("ダウンロード")
                .variant(ButtonVariant::Outline)
                .disabled(busy)
                .on_press(move |s: &mut AppState| s.prepare_voice_model(prepare_id.clone()))
                .build(k)
        });
    let mut column = col().w_full().gap(space::S1);
    if let Some(progress) = progress {
        let label = match progress.total {
            Some(total) if total > 0 => format!(
                "ダウンロード中 {} / {}",
                crate::voice::size_text(progress.received),
                crate::voice::size_text(total)
            ),
            _ => "準備中…".to_owned(),
        };
        column = column.child(
            Progress::new(state.voice_ui.progress(model.id))
                .label(label)
                .build(k),
        );
    }
    if let Some(setup) = setup {
        if progress.is_none() {
            column = column.child(Progress::new(None).label("準備中…").build(k));
        }
        column = column.child(
            text(setup.clone())
                .font(k.ty.small)
                .color(k.c.text_muted)
                .wrap_anywhere(),
        );
    }
    column.child(row)
}

fn cloud_voice(state: &AppState, k: &Kit, out: &mut Vec<El>) {
    out.push(field(
        "Base URL",
        TextInput::new(&state.voice_cloud_url_input)
            .width(None)
            .placeholder("https://api.openai.com/v1")
            .on_edit(|s: &mut AppState| &mut s.voice_cloud_url_input)
            .on_submit(|s: &mut AppState, _tx| s.apply_voice_cloud())
            .build(k)
            .key("settings-voice-cloud-url"),
        k,
    ));
    out.push(field(
        "モデル",
        TextInput::new(&state.voice_cloud_model_input)
            .width(None)
            .placeholder("gpt-4o-mini-transcribe")
            .on_edit(|s: &mut AppState| &mut s.voice_cloud_model_input)
            .on_submit(|s: &mut AppState, _tx| s.apply_voice_cloud())
            .build(k)
            .key("settings-voice-cloud-model"),
        k,
    ));
    out.push(
        row().w_full().justify_end().child(
            Button::new("URL とモデルを保存")
                .variant(ButtonVariant::Neutral)
                .on_press(|s: &mut AppState| s.apply_voice_cloud())
                .build(k),
        ),
    );
    let key_state = if state.voice_key.trim().is_empty() {
        "未設定"
    } else {
        "保存済み（OS の資格情報ストア）"
    };
    out.push(field(
        "API キー",
        col()
            .w_full()
            .gap(space::S2)
            .child(
                TextInput::new(&state.voice_key_input)
                    .width(None)
                    .placeholder("API キーを入力")
                    .secure()
                    .on_edit(|s: &mut AppState| &mut s.voice_key_input)
                    .on_submit(|s: &mut AppState, _tx| s.save_voice_key())
                    .build(k)
                    .key("settings-voice-key"),
            )
            .child(
                row()
                    .w_full()
                    .gap(space::S2)
                    .center_y()
                    .child(text(key_state).font(k.ty.small).color(k.c.text_muted))
                    .child(spacer())
                    .child(
                        Button::new("キーを保存")
                            .variant(ButtonVariant::Neutral)
                            .on_press(|s: &mut AppState| s.save_voice_key())
                            .build(k),
                    )
                    .child(
                        Button::new("キーを削除")
                            .variant(ButtonVariant::Ghost)
                            .on_press(|s: &mut AppState| s.forget_voice_key())
                            .build(k),
                    ),
            ),
        k,
    ));
    out.push(note(
        "録音した音声は Base URL のサーバーへ送信されます。キーは設定ファイルには保存しません。",
        k.c.text_faint,
        k,
    ));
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
/// The label stands level with the control's first line (a 28pt control
/// row), so a control that grows downward (a wrapped note, a second line)
/// keeps its label at its top.
fn field(label: &str, control: El, k: &Kit) -> El {
    row()
        .w_full()
        .min_h(size::ROW)
        .gap(space::S4)
        .items_start()
        .child(
            row()
                .w(FIELD_KEY)
                .min_w(FIELD_KEY)
                .h(size::ROW)
                .center_y()
                .child(
                    text(label)
                        .font(k.ty.small)
                        .color(k.c.text_muted)
                        .shrink()
                        .min_w(0.0)
                        .truncate(),
                ),
        )
        .child(
            col()
                .grow(1.0)
                .shrink()
                .min_w(0.0)
                .min_h(size::ROW)
                .justify_center()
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
