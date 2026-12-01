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

    stack = stack.child(composer_box(state, composer, k, layer));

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
    let enabled = can_send && !state.draft.text.trim().is_empty();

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
        .child(
            TextArea::new(&state.draft)
                .plain()
                .auto_grow(3, 10)
                .width(None)
                .label("Message")
                .placeholder("指示を入力…")
                .on_edit(|s: &mut AppState| &mut s.draft)
                .on_submit(|s: &mut AppState, tx| s.send_composer(tx))
                .build(k)
                .key("composer-draft")
                .min_h(76.0),
        )
        .child(
            row()
                .w_full()
                .h(26.0)
                .gap(space::S3)
                .center_y()
                .child(model_picker(state, composer, k, layer))
                .child(spacer())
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
        Some(NodeModelsState::Loading) => {
            menu = menu.item(
                MenuItem::new("読み込み中…")
                    .key("composer-model-loading")
                    .disabled(true),
            );
        }
        Some(NodeModelsState::Failed(error)) => {
            menu = menu.item(
                MenuItem::new("モデル一覧の取得に失敗しました")
                    .key("composer-model-failed")
                    .description(error.clone())
                    .danger(true)
                    .disabled(true),
            );
        }
        Some(NodeModelsState::Loaded(listing)) if listing.models.is_empty() => {
            menu = menu.item(
                MenuItem::new("このノードが使えるモデルがありません")
                    .key("composer-model-empty")
                    .description("認証を設定してください")
                    .disabled(true),
            );
        }
        Some(NodeModelsState::Loaded(listing)) => {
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
                let on = model.auth.configured;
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
        Some(NodeModelsState::Loading) => {
            list = list.child(text("読み込み中…").font(k.ty.small).color(k.c.text_muted));
        }
        Some(NodeModelsState::Failed(error)) => {
            list = list.child(
                text(error.clone())
                    .font(k.ty.small)
                    .color(k.c.danger.fg)
                    .wrap_anywhere(),
            );
        }
        Some(NodeModelsState::Loaded(listing)) if listing.models.is_empty() => {
            list = list.child(
                text("このノードが使えるモデルがありません。認証を設定してください。")
                    .font(k.ty.small)
                    .color(k.c.text_muted),
            );
        }
        Some(NodeModelsState::Loaded(listing)) => {
            for model in &listing.models {
                let value = format!("{}/{}", model.provider, model.id);
                let on = model.auth.configured;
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
    list
}
