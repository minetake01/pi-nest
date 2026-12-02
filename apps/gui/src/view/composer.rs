//! The composer screen: the main pane itself when starting a new session.
//!
//! A new session begins with its first message, not with a modal form. The
//! centered composer matches the chat screen's input box, with compact project
//! and node pickers sitting directly above it and the first turn's model
//! picker beside the send button.

use rune::{El, col, row, spacer, text};
use rune_kit::{Button, ButtonVariant, Kit, Menu, MenuItem, Placement, TextArea, TextInput};

use crate::app::{AppState, ComposerTarget, NewSessionComposer};
use crate::model::{NodeModelsState, cwd_basename, short_id};
use crate::tokens::{radius, size, space};
use crate::view::icons;
use crate::view::widgets::{dot, spinner};

pub fn body(state: &AppState, caption: f32, k: &Kit, layer: &mut Vec<El>) -> El {
    let Some(composer) = &state.new_session else {
        return rune::el().h(0.0);
    };

    let header = row()
        .key("composer-header")
        .window_drag()
        .w_full()
        .h(size::HEAD)
        .pl(space::S5)
        .pr(space::S5 + caption)
        .center_y()
        .fill(k.c.bg_base)
        .child(
            text("新規セッション")
                .font(k.ty.ui_medium)
                .color(k.c.text_base),
        )
        .child(spacer());

    let mut stack = col()
        .key("composer-column")
        .w(state.chat_width)
        .min_w(0.0)
        .gap(space::S3)
        .child(toolbar(state, composer, k, layer));

    if matches!(composer.target, ComposerTarget::Path) {
        let mut path_bar = row()
            .key("composer-path-bar")
            .w_full()
            .gap(space::S2)
            .center_y()
            .child(
                TextInput::new(state.composer_path())
                    .placeholder("ノード上の絶対パス（例: C:\\work\\pinest）")
                    .on_edit(|s: &mut AppState| s.composer_path_mut())
                    .build(k)
                    .key("composer-path-input")
                    .grow(1.0),
            );
        if state.composer_can_pick_local_folder() {
            path_bar = path_bar.child(
                Button::new("フォルダを選択…")
                    .variant(ButtonVariant::Outline)
                    .on_press_tx(|s: &mut AppState, tx| s.pick_composer_folder(tx))
                    .build(k)
                    .key("composer-path-browse"),
            );
        }
        stack = stack.child(path_bar);
    }

    if let Some(menu) = slash_menu(state, k) {
        stack = stack.child(menu);
    }
    stack = stack.child(composer_box(state, composer, k, layer));
    if let Some(line) = voice_status_line(state, k) {
        stack = stack.child(line);
    }

    if let Some(error) = &composer.error {
        stack = stack.child(
            row().key("composer-error").w_full().px(space::S2).child(
                text(error)
                    .font(k.ty.small)
                    .color(k.c.danger.fg)
                    .wrap_anywhere(),
            ),
        );
    }
    if let Some(notice) = &state.composer_notice {
        stack = stack.child(
            row().key("composer-notice").w_full().px(space::S2).child(
                text(notice)
                    .font(k.ty.small)
                    .color(k.c.text_muted)
                    .wrap_anywhere(),
            ),
        );
    }

    let center = col()
        .key("composer-body")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .px(space::S5)
        .pb(48.0)
        .center()
        .child(stack);

    col()
        .key("composer-screen")
        .w_full()
        .h_full()
        .min_h(0.0)
        .fill(k.c.page)
        .on_drop_files(|s: &mut AppState, files, _tx| s.attach_files(files))
        .child(header)
        .child(center)
}

fn toolbar(state: &AppState, composer: &NewSessionComposer, k: &Kit, layer: &mut Vec<El>) -> El {
    row()
        .key("composer-toolbar")
        .w_full()
        .gap(space::S2)
        .center_y()
        .child(project_picker(state, composer, k, layer))
        .child(node_picker(state, composer, k, layer))
        .child(spacer())
}

fn project_picker(
    state: &AppState,
    composer: &NewSessionComposer,
    k: &Kit,
    layer: &mut Vec<El>,
) -> El {
    let label = match &composer.target {
        ComposerTarget::None => "プロジェクトなし".to_owned(),
        ComposerTarget::Project(project_id) => state
            .project_name(Some(project_id))
            .unwrap_or_else(|| short_id(project_id)),
        ComposerTarget::Path => {
            let trimmed = composer.path_input.text.trim();
            if trimmed.is_empty() {
                "パスを指定".to_owned()
            } else {
                cwd_basename(trimmed).unwrap_or_else(|| trimmed.to_owned())
            }
        }
    };

    let open = composer.project_menu_open;
    let trigger = row()
        .key("composer-project-trigger")
        .role("button")
        .label(format!("プロジェクト: {label}"))
        .h(size::ROW)
        .px(space::S3)
        .gap(space::S2)
        .center_y()
        .radius(radius::R1)
        .fill(if open { k.c.pressed } else { k.c.page })
        .hover_fill(if open { k.c.pressed } else { k.c.hover })
        .on_press(|s: &mut AppState| s.toggle_composer_project_menu())
        .child(rune::icon(&icons::FOLDER, 13.0).color(k.c.text_muted))
        .child(text(label).font(k.ty.ui).color(k.c.text_base))
        .child(rune::icon(&icons::CHEVRON_DOWN, 12.0).color(k.c.text_faint));

    let mut menu = Menu::new("composer-project-menu")
        .label("プロジェクトを選択")
        .trigger(trigger)
        .placement(Placement::BottomStart)
        .min_width(280.0)
        .open(open)
        .on_close(|s: &mut AppState| s.close_composer_menus())
        .item(
            MenuItem::new("プロジェクトなし")
                .key("composer-target-none")
                .description("専用の一時ディレクトリで開始")
                .checked(matches!(composer.target, ComposerTarget::None))
                .on_select(|s: &mut AppState| s.set_composer_target(ComposerTarget::None)),
        );

    let node_projects: Vec<(String, String, String)> = composer
        .node_id
        .as_deref()
        .and_then(|node_id| state.node(node_id))
        .map(|node| {
            node.projects
                .iter()
                .filter_map(|project| {
                    let path = project.local_path.clone()?;
                    let name = state
                        .project_name(Some(&project.project_id))
                        .unwrap_or_else(|| short_id(&project.project_id));
                    Some((project.project_id.clone(), name, path))
                })
                .collect()
        })
        .unwrap_or_default();

    if !node_projects.is_empty() {
        menu = menu.separator();
        for (project_id, name, path) in node_projects {
            let checked = composer.target == ComposerTarget::Project(project_id.clone());
            let pid = project_id.clone();
            menu = menu.item(
                MenuItem::new(name)
                    .key(format!("composer-project-{project_id}"))
                    .description(path)
                    .checked(checked)
                    .on_select(move |s: &mut AppState| {
                        s.set_composer_target(ComposerTarget::Project(pid.clone()))
                    }),
            );
        }
    }

    let path_desc = if state.composer_can_pick_local_folder() {
        "フォルダを選択して開始"
    } else {
        "ノード上の絶対パスを入力"
    };
    menu = menu.separator().item(
        MenuItem::new("パスを指定…")
            .key("composer-target-path")
            .description(path_desc)
            .checked(matches!(composer.target, ComposerTarget::Path))
            .on_select_tx(|s: &mut AppState, tx| s.choose_composer_path(tx)),
    );

    menu.build(k, layer)
}

fn node_picker(
    state: &AppState,
    composer: &NewSessionComposer,
    k: &Kit,
    layer: &mut Vec<El>,
) -> El {
    let current = composer.node_id.as_deref().and_then(|id| state.node(id));
    let (label, online) = match current {
        Some(node) => (short_id(&node.node_id), node.online),
        None => ("ノードなし".to_owned(), false),
    };

    let open = composer.node_menu_open;
    let trigger = row()
        .key("composer-node-trigger")
        .role("button")
        .label(format!("ノード: {label}"))
        .h(size::ROW)
        .px(space::S3)
        .gap(space::S2)
        .center_y()
        .radius(radius::R1)
        .fill(if open { k.c.pressed } else { k.c.page })
        .hover_fill(if open { k.c.pressed } else { k.c.hover })
        .on_press(|s: &mut AppState| s.toggle_composer_node_menu())
        .child(dot(if online {
            k.c.success.fg
        } else {
            k.c.text_faint
        }))
        .child(text(label).font(k.ty.ui).color(if online {
            k.c.text_base
        } else {
            k.c.text_muted
        }))
        .child(rune::icon(&icons::CHEVRON_DOWN, 12.0).color(k.c.text_faint));

    let mut menu = Menu::new("composer-node-menu")
        .label("ノードを選択")
        .trigger(trigger)
        .placement(Placement::BottomStart)
        .min_width(220.0)
        .open(open)
        .on_close(|s: &mut AppState| s.close_composer_menus());

    if state.nodes.is_empty() {
        menu = menu.item(
            MenuItem::new("ノードがありません")
                .key("composer-node-empty")
                .description("pi-node を起動してください")
                .disabled(true),
        );
    } else {
        for node in &state.nodes {
            let selected = composer.node_id.as_deref() == Some(node.node_id.as_str());
            let node_id = node.node_id.clone();
            let mut item = MenuItem::new(short_id(&node.node_id))
                .key(format!("composer-node-{}", node.node_id))
                .lead(dot(if node.online {
                    k.c.success.fg
                } else {
                    k.c.text_faint
                }))
                .checked(selected);
            if !node.online {
                item = item.description("オフライン").disabled(true);
            } else {
                item = item.on_select(move |s: &mut AppState| s.set_composer_node(node_id.clone()));
            }
            menu = menu.item(item);
        }
    }

    menu.build(k, layer)
}

fn composer_box(
    state: &AppState,
    composer: &NewSessionComposer,
    k: &Kit,
    layer: &mut Vec<El>,
) -> El {
    let can_send = !composer.creating && state.ws_ready() && composer.node_id.is_some();
    let enabled =
        can_send && (!state.draft.text.trim().is_empty() || !state.attachments.is_empty());

    let send_button = if composer.creating {
        row()
            .key("composer-send-button")
            .h(26.0)
            .px(space::S3)
            .gap(space::S2)
            .center_y()
            .radius(13.0)
            .fill(k.c.layer_03)
            .child(spinner(k))
            .child(text("作成中…").font(k.ty.small).color(k.c.text_muted))
    } else {
        row()
            .key("composer-send-button")
            .role("button")
            .label("送信")
            .w(26.0)
            .h(26.0)
            .center()
            .radius(13.0)
            .fill(if can_send {
                k.c.bg_accent
            } else {
                k.c.border_base
            })
            .opacity(if enabled || !can_send { 1.0 } else { 0.85 })
            .hit()
            .disabled(!enabled)
            .on_press_tx(|s: &mut AppState, tx| s.send_composer(tx))
            .child(rune::icon(&icons::ARROW_UP, 14.0).color(k.c.text_contrast))
    };

    col()
        .key("composer-send")
        .w_full()
        .py(space::S3 + size::HAIRLINE)
        .px(space::S4 + size::HAIRLINE)
        .gap(space::S2)
        .radius(radius::R2)
        .fill(k.c.layer_01)
        .border(size::HAIRLINE, k.c.border_base)
        .on_drop_files(|s: &mut AppState, files, _tx| s.attach_files(files))
        .on_key_preview(AppState::slash_key)
        .child(
            TextArea::new(&state.draft)
                .plain()
                .auto_grow(3, 10)
                .width(None)
                .label("Message")
                .placeholder("指示を入力…")
                .on_edit(|s: &mut AppState| &mut s.draft)
                .on_input_paste(|s: &mut AppState, content, _tx| s.paste_clipboard(content))
                .on_submit(|s: &mut AppState, tx| s.send_composer(tx))
                .build(k)
                .key("composer-draft")
                .min_h(76.0),
        )
        .child(attachment_row(state, k))
        .child(
            row()
                .w_full()
                .h(26.0)
                .gap(space::S3)
                .center_y()
                .child(attach_button(state, k))
                .child(model_picker(state, composer, k, layer))
                .child(spacer())
                .child(voice_button(state, k))
                .child(send_button),
        )
}

/// The new session's model picker, next to the send button: the model the
/// first turn runs on, before there is a session to switch later. The menu
/// lists the chosen node's models and re-reads it on every open, so a
/// credential added meanwhile shows without a restart; nothing picked falls
/// back to the node's default at creation.
fn model_picker(
    state: &AppState,
    composer: &NewSessionComposer,
    k: &Kit,
    layer: &mut Vec<El>,
) -> El {
    let Some(node_id) = composer.node_id.as_deref() else {
        return text("モデル: ノード未選択")
            .font(k.ty.small)
            .color(k.c.text_faint);
    };
    let Some(node) = state.node(node_id) else {
        return text("モデル: ノード未選択")
            .font(k.ty.small)
            .color(k.c.text_faint);
    };

    let listing = state.node_models_of(node_id);
    let label = match (&composer.model, listing) {
        (Some(model), _) => model.clone(),
        (None, Some(NodeModelsState::Loaded(listing))) => match listing.default_reference() {
            Some(default) => format!("{default}（デフォルト）"),
            None => "デフォルト".to_owned(),
        },
        (None, _) => "デフォルト".to_owned(),
    };

    let open = composer.model_menu_open && node.online;
    let trigger = row()
        .key("composer-model-trigger")
        .role("button")
        .label(format!("モデル: {label}"))
        .h(20.0)
        .px(space::S2)
        .gap(space::S1)
        .center_y()
        .radius(radius::R1)
        .fill(if open { k.c.pressed } else { k.c.layer_01 })
        .hover_fill(if open { k.c.pressed } else { k.c.hover })
        .hit()
        .disabled(!node.online || !state.ws_ready())
        .on_press(|s: &mut AppState| s.toggle_composer_model_menu())
        .child(text(label).font(k.ty.small).color(if node.online {
            k.c.text_base
        } else {
            k.c.text_faint
        }))
        .child(rune::icon(&icons::CHEVRON_DOWN, 10.0).color(k.c.text_faint));

    let mut menu = Menu::new("composer-model-menu")
        .label("初回ターンのモデルを選択")
        .trigger(trigger)
        .placement(Placement::TopStart)
        .min_width(300.0)
        .open(open)
        .on_close(|s: &mut AppState| s.close_composer_menus());

    match listing {
        None => {
            menu = menu.item(
                MenuItem::new("モデル一覧を取得できません")
                    .key("composer-model-missing")
                    .description("ノードの接続を確認してください")
                    .disabled(true),
            );
        }
        Some(models) => {
            // The one status line the listing states (loading, failed, empty);
            // a pickable listing falls through to the choices.
            if let Some(status) = models.status_line() {
                let failed = matches!(models, NodeModelsState::Failed(_));
                let mut item = MenuItem::new(status.clone())
                    .key("composer-model-status")
                    .disabled(true);
                if failed {
                    item = item.danger(true);
                }
                menu = menu.item(item);
                if !matches!(models, NodeModelsState::Loading) {
                    return menu.build(k, layer);
                }
                return menu.build(k, layer);
            }
            let listing = models.loaded().expect("status_line was None");
            // The node default is the value an absent choice means.
            menu = menu.item(
                MenuItem::new("ノードのデフォルトに従う")
                    .key("composer-model-default")
                    .description("ノード設定の既定モデルで開始")
                    .checked(composer.model.is_none())
                    .on_select(|s: &mut AppState| s.set_composer_model(None)),
            );
            menu = menu.separator();
            for model in &listing.models {
                let value = format!("{}/{}", model.provider, model.id);
                let on = models.is_selectable(model);
                let current = composer.model.as_deref() == Some(value.as_str());
                let mut item = MenuItem::new(model.name.clone())
                    .key(format!("composer-model-{value}"))
                    .description(format!("{value} · 初回ターンのみに適用"))
                    .checked(current);
                if on {
                    let picked = value.clone();
                    item = item.on_select(move |s: &mut AppState| {
                        s.set_composer_model(Some(picked.clone()))
                    });
                } else {
                    item = item
                        .description(format!("{value} · 認証が未設定"))
                        .disabled(true);
                }
                menu = menu.item(item);
            }
        }
    }

    menu.build(k, layer)
}

/// The model list under the chat composer: one row per model the owning node
/// reported, with the session's current selection checked. A press switches
/// the session's model; the switch rides the standard `session/
/// set_config_option`, so the change lands in the record like any other.
pub fn chat_model_list(state: &AppState, k: &Kit) -> El {
    let mut list = col()
        .key("model-picker")
        .w_full()
        .pt(space::S1)
        .gap(0.0)
        .max_h(240.0);
    let listing = state
        .model_picker_node()
        .and_then(|node_id| state.node_models_of(&node_id));
    match listing {
        None => {
            list = list.child(
                text("このセッションのノードが分かりません")
                    .font(k.ty.small)
                    .color(k.c.danger.fg),
            );
        }
        Some(models) => {
            if let Some(status) = models.status_line() {
                let failed = matches!(models, NodeModelsState::Failed(_));
                list = list.child(
                    text(status)
                        .font(k.ty.small)
                        .color(if failed {
                            k.c.danger.fg
                        } else {
                            k.c.text_muted
                        })
                        .wrap_anywhere(),
                );
            } else {
                let listing = models.loaded().expect("status_line was None");
                for model in &listing.models {
                    let value = format!("{}/{}", model.provider, model.id);
                    let on = models.is_selectable(model);
                    list = list.child(
                        row()
                            .key(format!("model-picker:{}", value))
                            .role("button")
                            .label(format!("モデル {value}"))
                            .w_full()
                            .h(size::ROW)
                            .px(space::S3)
                            .gap(space::S2)
                            .center_y()
                            .radius(radius::R1)
                            .hover_fill(k.c.hover)
                            .hit()
                            .disabled(!on)
                            .on_press(move |s: &mut AppState| {
                                s.set_session_model(value.clone());
                            })
                            .child(text(model.name.clone()).font(k.ty.ui).color(if on {
                                k.c.text_base
                            } else {
                                k.c.text_faint
                            }))
                            .child(spacer())
                            .child(
                                text(model.provider.clone())
                                    .font(k.ty.small)
                                    .color(k.c.text_faint),
                            ),
                    );
                }
            }
        }
    }
    list
}

/// The files the next prompt will carry, as chips the user can take back off.
/// This is the visible half of `@path`: the prompt itself gets Pi's own
/// `<file name="…">` block or an image block.
pub fn attachment_row(state: &AppState, k: &Kit) -> El {
    let mut chips = row()
        .key("composer-attachments")
        .w_full()
        .gap(space::S2)
        .flex_wrap();
    for (index, attachment) in state.attachments.iter().enumerate() {
        chips = chips.child(
            row()
                .key(format!("attachment-{index}"))
                .h(22.0)
                .px(space::S2)
                .gap(space::S1)
                .center_y()
                .radius(radius::R1)
                .fill(k.c.layer_03)
                .child(rune::icon(&icons::PAPERCLIP, 11.0).color(k.c.text_muted))
                .child(
                    text(attachment.name.clone())
                        .font(k.ty.small)
                        .color(k.c.text_base)
                        .truncate(),
                )
                .child(
                    row()
                        .key(format!("attachment-remove-{index}"))
                        .role("button")
                        .label(format!("{} を外す", attachment.name))
                        .w(16.0)
                        .h(16.0)
                        .center()
                        .radius(radius::R1)
                        .hover_fill(k.c.hover)
                        .hit()
                        .on_press(move |s: &mut AppState| s.remove_attachment(index))
                        .child(text("×").font(k.ty.small).color(k.c.text_faint)),
                ),
        );
    }
    chips
}

/// The microphone beside the attach button. Its shape says what a press will
/// do: start listening, stop, or wait for the model; it is absent only when
/// the person turned voice input off.
pub fn voice_button(state: &AppState, k: &Kit) -> El {
    if !state.settings.voice_enabled {
        return rune::el().w(0.0).h(0.0);
    }
    let closed = state.screen == crate::app::Screen::Session
        && state.selected_data().is_some_and(|data| data.closed);
    match state.voice_ui.status {
        crate::voice::Status::Recording => row()
            .key("voice-button")
            .gap(space::S2)
            .center_y()
            .child(
                row()
                    .role("button")
                    .label("録音を停止")
                    .w(20.0)
                    .h(20.0)
                    .center()
                    .radius(radius::R1)
                    .fill(k.c.danger.bg)
                    .hover_fill(k.c.danger.bg)
                    .hit()
                    .on_press(|s: &mut AppState| s.stop_voice())
                    .child(rune::icon(&icons::MIC, 13.0).color(k.c.danger.fg)),
            )
            .child(
                rune::el()
                    .w(2.0)
                    .h(4.0 + state.voice.level() * 14.0)
                    .radius(1.0)
                    .fill(k.c.danger.fg),
            )
            .child(
                text(format!("{:.0}s", state.voice_ui.elapsed))
                    .font(k.ty.small)
                    .color(k.c.danger.fg),
            ),
        crate::voice::Status::Transcribing => row()
            .key("voice-button")
            .gap(space::S1)
            .center_y()
            .child(spinner(k))
            .child(text("認識中…").font(k.ty.small).color(k.c.text_muted)),
        crate::voice::Status::Preparing => row()
            .key("voice-button")
            .gap(space::S1)
            .center_y()
            .child(spinner(k))
            .child(text("準備中…").font(k.ty.small).color(k.c.text_muted)),
        crate::voice::Status::Idle => row()
            .key("voice-button")
            .role("button")
            .label("音声入力")
            .w(20.0)
            .h(20.0)
            .center()
            .radius(radius::R1)
            .hover_fill(k.c.hover)
            .hit()
            .disabled(closed)
            .on_press(|s: &mut AppState| s.start_voice())
            .child(rune::icon(&icons::MIC, 13.0).color(if closed {
                k.c.text_faint
            } else {
                k.c.text_muted
            })),
    }
}

/// One line under the composer for the state a person needs to know: what the
/// microphone is doing, or why it could not.
pub fn voice_status_line(state: &AppState, k: &Kit) -> Option<El> {
    if state.screen == crate::app::Screen::Session
        && state.selected_data().is_some_and(|data| data.closed)
    {
        return None;
    }
    let (message, color) = match state.voice_ui.status {
        crate::voice::Status::Recording => (
            format!(
                "録音中 {:.0} 秒 · マイクをもう一度押すと停止して文字起こしします",
                state.voice_ui.elapsed
            ),
            k.c.danger.fg,
        ),
        crate::voice::Status::Transcribing => (
            state
                .voice_ui
                .setup
                .get(&state.settings.voice_local_model)
                .cloned()
                .unwrap_or_else(|| "文字起こし中…".to_owned()),
            k.c.text_muted,
        ),
        crate::voice::Status::Preparing => (
            state
                .voice_ui
                .setup
                .get(&state.settings.voice_local_model)
                .cloned()
                .unwrap_or_else(|| "音声モデルを準備中…".to_owned()),
            k.c.text_muted,
        ),
        crate::voice::Status::Idle => {
            if let Some(error) = &state.voice_ui.error {
                (error.clone(), k.c.danger.fg)
            } else if let Some(notice) = &state.voice_ui.notice {
                (notice.clone(), k.c.text_muted)
            } else {
                return None;
            }
        }
    };
    Some(
        row()
            .key("voice-status")
            .w_full()
            .px(space::S2)
            .child(text(message).font(k.ty.small).color(color).wrap_anywhere()),
    )
}

/// The `+` button that sits immediately left of the model picker.
pub fn attach_button(state: &AppState, k: &Kit) -> El {
    row()
        .key("attach-button")
        .role("button")
        .label("ファイルを添付")
        .w(20.0)
        .h(20.0)
        .center()
        .radius(radius::R1)
        .hover_fill(k.c.hover)
        .hit()
        .disabled(!state.can_attach_files())
        .on_press_tx(|s: &mut AppState, tx| s.pick_attachments(tx))
        .child(rune::icon(&icons::PLUS, 13.0).color(k.c.text_muted))
}

/// The slash-command menu while the first line names a command. Pi's built-in
/// terminal commands are not here; these are the extension commands, prompt
/// templates and skills `prompt` itself accepts.
pub fn slash_menu(state: &AppState, k: &Kit) -> Option<El> {
    state.slash_prefix()?;
    let candidates = state.slash_candidates();
    let selected = state.slash_selected();
    let mut menu = col()
        .key("slash-menu")
        .w_full()
        .gap(0.0)
        .radius(radius::R2)
        .fill(k.c.layer_02)
        .border(size::HAIRLINE, k.c.border_base)
        .child(
            row()
                .w_full()
                .h(24.0)
                .px(space::S3)
                .gap(space::S2)
                .center_y()
                .child(text("/ コマンド").font(k.ty.small).color(k.c.text_faint))
                .child(spacer())
                .child(
                    text("↑↓ 選択 · Tab/Enter 決定 · Esc 閉じる")
                        .font(k.ty.small)
                        .color(k.c.text_faint),
                ),
        );
    if candidates.is_empty() {
        let loaded = state
            .selected_data()
            .is_some_and(|data| data.commands_loaded);
        menu = menu.child(
            row().w_full().h(size::ROW).px(space::S3).center_y().child(
                text(if loaded {
                    "一致するコマンドがありません".to_owned()
                } else {
                    "一致するコマンドがありません（ノードのコマンドはまだ届いていません）"
                        .to_owned()
                })
                .font(k.ty.small)
                .color(k.c.text_muted),
            ),
        );
        return Some(menu);
    }
    for (index, command) in candidates.iter().enumerate() {
        let name = command.name.clone();
        let mut item = row()
            .key(format!("slash-command:{}", command.name))
            .role("button")
            .label(format!("/{} {}", command.name, command.description))
            .w_full()
            .h(size::ROW)
            .px(space::S3)
            .gap(space::S2)
            .center_y()
            .fill(if index == selected {
                k.c.pressed
            } else {
                k.c.layer_02
            })
            .hover_fill(k.c.hover)
            .hit()
            .on_press(move |s: &mut AppState| s.choose_slash_command(&name))
            .child(
                text(format!("/{}", command.name))
                    .font(k.ty.ui_medium)
                    .color(k.c.text_base),
            )
            .child(spacer());
        if !command.description.is_empty() {
            item = item.child(
                text(command.description.clone())
                    .font(k.ty.small)
                    .color(k.c.text_muted)
                    .truncate(),
            );
        }
        if let Some(source) = command.source_label() {
            item = item.child(text(source).font(k.ty.small).color(k.c.text_faint));
        }
        menu = menu.child(item);
    }
    Some(menu)
}
