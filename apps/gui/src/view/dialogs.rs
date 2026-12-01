//! The dialogs: connecting, creating a session, and looking at one quoted event.
//!
//! They are few and each answers one question, so they live together.

use rune::{El, ScrollSpec, col, row, spacer, text};
use rune_kit::{Button, ButtonVariant, Kit, Switch, TextInput};

use crate::app::{AppState, Connection, EvidenceDetail, NewSessionDialog, SettingsSection};
use crate::config::Source;
use crate::model::short_id;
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
                .color(k.c.text_base),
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

/// A new session: on which node, in which directory. The node is the first
/// choice because the directories are that node's.
pub fn new_session(state: &AppState, dialog: &NewSessionDialog, k: &Kit, layer: &mut Vec<El>) {
    let mut body = col()
        .key("new-session-form")
        .w_full()
        .px(DIALOG_PAD)
        .pb(DIALOG_PAD)
        .gap(space::S5);

    let mut nodes = col().w_full().gap(space::S2).child(label("ノード", k));
    if state.nodes.is_empty() {
        nodes = nodes.child(note(
            "Hub に登録されたノードがありません。pi-node を起動してください。",
            k.c.text_faint,
            k,
        ));
    }
    let mut node_rows = row().w_full().gap(space::S2).flex_wrap();
    for node in &state.nodes {
        let selected = dialog.node_id.as_deref() == Some(node.node_id.as_str());
        let node_id = node.node_id.clone();
        let mut chip = row()
            .key(format!("new-node-{}", node.node_id))
            .role("radio")
            .label(node.node_id.clone())
            .checked(selected)
            .h(size::ROW)
            .px(space::S3)
            .gap(space::S2)
            .center_y()
            .radius(radius::R1)
            .fill(if selected { k.c.pressed } else { k.c.layer_02 })
            .border(
                size::HAIRLINE,
                if selected {
                    k.c.border_focus
                } else {
                    k.c.border_base
                },
            )
            .child(crate::view::widgets::dot(if node.online {
                k.c.success.fg
            } else {
                k.c.text_faint
            }))
            .child(
                text(short_id(&node.node_id))
                    .font(k.ty.ui)
                    .color(if node.online {
                        k.c.text_base
                    } else {
                        k.c.text_faint
                    }),
            );
        if !node.online {
            chip = chip
                .child(text("オフライン").font(k.ty.small).color(k.c.text_faint))
                .disabled(true);
        } else {
            chip = chip
                .hover_fill(k.c.hover)
                .on_press(move |s: &mut AppState| {
                    let project_id = s
                        .nodes
                        .iter()
                        .find(|node| node.node_id == node_id)
                        .and_then(|node| {
                            node.projects
                                .iter()
                                .find(|project| project.local_path.is_some())
                                .map(|project| project.project_id.clone())
                        });
                    if let Some(dialog) = s.new_session.as_mut() {
                        dialog.node_id = Some(node_id.clone());
                        dialog.project_id = project_id;
                        dialog.use_custom = false;
                        dialog.error = None;
                    }
                });
        }
        node_rows = node_rows.child(chip);
    }
    body = body.child(nodes.child(node_rows));

    if let Some(node) = dialog
        .node_id
        .as_deref()
        .and_then(|node_id| state.nodes.iter().find(|node| node.node_id == node_id))
    {
        let mut place = col()
            .w_full()
            .gap(space::S2)
            .child(label("作業ディレクトリ", k));
        let projects: Vec<_> = node
            .projects
            .iter()
            .filter(|project| project.local_path.is_some())
            .collect();
        if projects.is_empty() {
            place = place.child(note(
                "このノードにはまだプロジェクトがありません。下にパスを入力してください。",
                k.c.text_faint,
                k,
            ));
        }
        for project in projects {
            let selected = !dialog.use_custom
                && dialog.project_id.as_deref() == Some(project.project_id.as_str());
            let name = state
                .project_name(Some(&project.project_id))
                .unwrap_or_else(|| short_id(&project.project_id));
            let path = project.local_path.clone().unwrap_or_default();
            let project_id = project.project_id.clone();
            place = place.child(
                row()
                    .key(format!("new-project-{}", project.project_id))
                    .role("radio")
                    .label(name.clone())
                    .checked(selected)
                    .w_full()
                    .h(size::E + 8.0)
                    .px(space::S4)
                    .gap(space::S3)
                    .center_y()
                    .radius(radius::R1)
                    .fill(if selected { k.c.pressed } else { k.c.layer_02 })
                    .hover_fill(if selected { k.c.pressed } else { k.c.hover })
                    .border(
                        size::HAIRLINE,
                        if selected {
                            k.c.border_focus
                        } else {
                            k.c.border_base
                        },
                    )
                    .child(text(name).font(k.ty.ui).color(k.c.text_base))
                    .child(spacer())
                    .child(
                        text(path)
                            .font(k.ty.small)
                            .color(k.c.text_faint)
                            .shrink()
                            .truncate(),
                    )
                    .on_press(move |s: &mut AppState| {
                        if let Some(dialog) = s.new_session.as_mut() {
                            dialog.project_id = Some(project_id.clone());
                            dialog.use_custom = false;
                            dialog.error = None;
                        }
                    }),
            );
        }
        place = place.child(
            Switch::new(dialog.use_custom)
                .label("別のパスを入力する")
                .on_toggle(|s: &mut AppState| {
                    if let Some(dialog) = s.new_session.as_mut() {
                        dialog.use_custom = !dialog.use_custom;
                        dialog.project_id = None;
                    }
                })
                .build(k),
        );
        if dialog.use_custom {
            place = place.child(
                TextInput::new(&dialog.custom_path)
                    .placeholder("ノード上の絶対パス（例: C:\\work\\pinest）")
                    .on_edit(|s: &mut AppState| {
                        &mut s
                            .new_session
                            .as_mut()
                            .expect("new session dialog")
                            .custom_path
                    })
                    .build(k)
                    .key("new-session-path"),
            );
        }
        body = body.child(place);
    }

    if let Some(error) = &dialog.error {
        body = body.child(note(error, k.c.danger.fg, k));
    }
    let can_create = !dialog.creating
        && dialog.node_id.is_some()
        && (dialog.project_id.is_some()
            || (dialog.use_custom && !dialog.custom_path.text.trim().is_empty()));
    let footer = row()
        .key("new-session-footer")
        .w_full()
        .px(DIALOG_PAD)
        .py(space::S4)
        .gap(space::S3)
        .justify_end()
        .border_sides([size::HAIRLINE, 0.0, 0.0, 0.0], k.c.border_base)
        .child(
            Button::new("キャンセル")
                .variant(ButtonVariant::Ghost)
                .on_press(|s: &mut AppState| s.new_session = None)
                .build(k),
        )
        .child(
            Button::new(if dialog.creating {
                "作成中…"
            } else {
                "セッションを作成"
            })
            .variant(ButtonVariant::Submit)
            .disabled(!can_create)
            .on_press(|s: &mut AppState| s.create_session())
            .build(k)
            .key("new-session-create"),
        );

    rune_kit::Dialog::new("new-session", "新規セッション")
        .description("どのノードの、どのディレクトリで作業するかを選びます。")
        .width(560.0)
        .fit()
        .open(true)
        .child(body)
        .child(footer)
        .on_close(|s: &mut AppState| s.new_session = None)
        .build(k, layer);
}

/// The dialog header's own inset, which the body keeps so its edges line up.
const DIALOG_PAD: f32 = space::S5;

fn label(title: &str, k: &Kit) -> El {
    text(title).font(k.ty.small_medium).color(k.c.text_muted)
}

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
