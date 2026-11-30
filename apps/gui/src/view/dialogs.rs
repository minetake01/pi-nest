//! The dialogs: connecting, creating a session, and looking at one quoted event.
//!
//! They are few and each answers one question, so they live together.

use rune::{El, col, row, spacer, text};
use rune_kit::{Button, ButtonVariant, Kit, Switch, TextInput};

use crate::app::{AppState, Connection, EvidenceDetail, NewSessionDialog};
use crate::model::{short_id, truncate};
use crate::tokens::{size, space};

pub fn settings_view(state: &AppState, k: &Kit) -> El {
    let card = col()
        .key("settings-card")
        .w(620.0)
        .padding(space::XL)
        .gap(space::MD)
        .radius(k.radius.lg)
        .fill(k.c.surface_base)
        .border(1.0, k.c.border_base)
        .child(
            text("PiNest に接続")
                .font(k.ty.ui_medium)
                .color(k.c.text_base),
        )
        .child(
            text("Hub の UI トークンには hub:ui スコープが必要です。")
                .font(k.ty.small)
                .color(k.c.text_muted),
        )
        .child(
            TextInput::new(&state.hub_url_input)
                .label("Hub URL")
                .placeholder("http://127.0.0.1:8080")
                .on_edit(|s: &mut AppState| &mut s.hub_url_input)
                .build(k),
        )
        .child(
            TextInput::new(&state.token_input)
                .label("UI token")
                .placeholder("Bearer token")
                .secure()
                .on_edit(|s: &mut AppState| &mut s.token_input)
                .build(k),
        );

    let mut card = card;
    if let Some(error) = &state.connect_error {
        card = card.child(text(error).font(k.ty.small).color(k.c.danger.fg));
    }
    if let Some(warning) = &state.token_warning {
        card = card.child(text(warning).font(k.ty.small).color(k.c.warning.fg));
    }
    if let Some(error) = &state.last_error {
        card = card.child(text(error).font(k.ty.small).color(k.c.danger.fg));
    }
    card = card
        .child(
            row()
                .w_full()
                .gap(space::SM)
                .justify_between()
                .child(
                    Button::new("保存済みトークンを削除")
                        .variant(ButtonVariant::Outline)
                        .on_press(|s: &mut AppState| s.forget_saved_token())
                        .build(k),
                )
                .child(
                    Button::new(if state.connection == Connection::Connecting {
                        "接続中…"
                    } else {
                        "接続"
                    })
                    .variant(ButtonVariant::Submit)
                    .on_press_tx(|s: &mut AppState, tx| s.connect_from_settings(tx))
                    .build(k),
                ),
        )
        .child(
            text("CLI > 環境変数 > ~/.pi-nest/runtime-env.json > 保存済み設定 の順で読みます。")
                .font(k.ty.small)
                .color(k.c.text_faint),
        );

    if state.connection != Connection::Disconnected {
        card = card.child(
            Button::new("設定を閉じる")
                .variant(ButtonVariant::Outline)
                .on_press(|s: &mut AppState| s.close_settings())
                .build(k),
        );
    }

    col().w_full().h_full().center().fill(k.c.page).child(card)
}

pub fn new_session(state: &AppState, dialog: &NewSessionDialog, k: &Kit, layer: &mut Vec<El>) {
    let mut body = col().w_full().gap(space::MD);
    body = body.child(
        text("ノードを選択")
            .font(k.ty.small_medium)
            .color(k.c.text_muted),
    );
    let mut node_rows = row().w_full().gap(space::SM).flex_wrap();
    for node in &state.nodes {
        let selected = dialog.node_id.as_deref() == Some(node.node_id.as_str());
        let label = format!(
            "{} · {}",
            short_id(&node.node_id),
            if node.online { "online" } else { "offline" }
        );
        let node_id = node.node_id.clone();
        let button = Button::new(label)
            .variant(if selected {
                ButtonVariant::Contrast
            } else {
                ButtonVariant::Outline
            })
            .disabled(!node.online)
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
        node_rows = node_rows.child(button.build(k));
    }
    body = body.child(node_rows);

    if let Some(node) = dialog
        .node_id
        .as_deref()
        .and_then(|node_id| state.nodes.iter().find(|node| node.node_id == node_id))
    {
        body = body.child(
            text("プロジェクト")
                .font(k.ty.small_medium)
                .color(k.c.text_muted),
        );
        let mut project_rows = col().w_full().gap(space::XS);
        for project in node
            .projects
            .iter()
            .filter(|project| project.local_path.is_some())
        {
            let selected = !dialog.use_custom
                && dialog.project_id.as_deref() == Some(project.project_id.as_str());
            let name = state
                .project_name(Some(&project.project_id))
                .unwrap_or_else(|| short_id(&project.project_id));
            let path = project.local_path.clone().unwrap_or_default();
            let project_id = project.project_id.clone();
            let row_ = row()
                .key(format!("new-project-{}", project.project_id))
                .w_full()
                .h(size::ROW_CONTENT + 8.0)
                .px(space::MD)
                .gap(space::SM)
                .center_y()
                .radius(k.radius.sm)
                .fill(if selected { k.c.layer_03 } else { k.c.layer_01 })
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
                    text(truncate(&path, 44))
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                )
                .on_press(move |s: &mut AppState| {
                    if let Some(dialog) = s.new_session.as_mut() {
                        dialog.project_id = Some(project_id.clone());
                        dialog.use_custom = false;
                        dialog.error = None;
                    }
                });
            project_rows = project_rows.child(row_);
        }
        body = body.child(project_rows);
        body = body.child(
            row().w_full().gap(space::SM).center_y().child(
                Switch::new(dialog.use_custom)
                    .label("カスタムパスを使う")
                    .on_toggle(|s: &mut AppState| {
                        if let Some(dialog) = s.new_session.as_mut() {
                            dialog.use_custom = !dialog.use_custom;
                            dialog.project_id = None;
                        }
                    })
                    .build(k),
            ),
        );
        if dialog.use_custom {
            body = body.child(
                TextInput::new(&dialog.custom_path)
                    .label("Working directory")
                    .placeholder("C:\\work\\pinest")
                    .on_edit(|s: &mut AppState| {
                        &mut s
                            .new_session
                            .as_mut()
                            .expect("new session dialog")
                            .custom_path
                    })
                    .build(k),
            );
        }
    }

    if let Some(error) = &dialog.error {
        body = body.child(text(error).font(k.ty.small).color(k.c.danger.fg));
    }
    body = body.child(
        row()
            .w_full()
            .gap(space::SM)
            .justify_end()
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
                .disabled(dialog.creating)
                .on_press(|s: &mut AppState| s.create_session())
                .build(k),
            ),
    );

    rune_kit::Dialog::new("new-session", "新規セッション")
        .description("Hub に登録済みのプロジェクト、またはノード上の絶対パスを選びます。")
        .width(620.0)
        .open(true)
        .child(body)
        .on_close(|s: &mut AppState| s.new_session = None)
        .build(k, layer);
}

pub fn evidence(_state: &AppState, evidence: &EvidenceDetail, k: &Kit, layer: &mut Vec<El>) {
    let body = col()
        .w_full()
        .gap(space::SM)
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
        .open(true)
        .child(body)
        .on_close(|s: &mut AppState| s.evidence = None)
        .build(k, layer);
}
