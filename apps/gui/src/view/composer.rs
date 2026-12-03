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

    let header = crate::view::widgets::title_bar(
        "composer-header",
        text("新規セッション")
            .font(k.ty.ui_medium)
            .color(k.c.text_base)
            .truncate(),
        Vec::new(),
        None,
        caption,
        k,
    );

    let mut stack = col()
        .key("composer-column")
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
        stack = stack.child(composer_note("composer-error", error, k.c.danger.fg, k));
    }
    if let Some(notice) = &state.composer_notice {
        stack = stack.child(composer_note("composer-notice", notice, k.c.text_muted, k));
    }

    // The composer sits in the chat's reading lane, so a session's first
    // message is written in the box its later ones are, at the same edges.
    // The 48 below lifts the block to the pane's optical centre.
    let center = col()
        .key("composer-body")
        .w_full()
        .grow(1.0)
        .min_h(0.0)
        .pb(48.0)
        .justify_center()
        .child(crate::view::chat::reading_lane(
            "composer-lane",
            state,
            k,
            stack,
            false,
        ));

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

/// One line under the composer: why a send could not go, or what happened.
/// It starts where the box's contents start, under the `+`.
pub fn composer_note(key: &str, message: &str, ink: rune::Color, k: &Kit) -> El {
    row().key(key.to_owned()).w_full().px(BOX_INSET).child(
        text(message)
            .font(k.ty.small.lh(size::KV_LINE))
            .color(ink)
            .grow(1.0)
            .min_w(0.0)
            .wrap_anywhere(),
    )
}

/// The composer box's inner inset: the drawing's 8×12 padding inside a 1pt
/// border (`box-sizing: border-box`).
const BOX_INSET: f32 = space::S4 + size::HAIRLINE;

/// The composer box both screens write in: the field, the files it will
/// carry, and one bar of controls under it — attach and model at the left,
/// voice and send at the right. The model control gives way (it truncates)
/// before anything at the right does.
pub fn message_box(state: &AppState, key: &str, input: El, model: El, send: El, k: &Kit) -> El {
    let mut bar = row()
        .w_full()
        .h(26.0)
        .gap(space::S3)
        .center_y()
        .child(attach_button(state, k))
        .child(model)
        .child(spacer());
    if let Some(voice) = voice_button(state, k) {
        bar = bar.child(voice);
    }
    let mut box_ = col()
        .key(key.to_owned())
        .w_full()
        .pt(space::S3 + size::HAIRLINE)
        .pb(space::S3 + size::HAIRLINE)
        .px(BOX_INSET)
        .radius(radius::R2)
        .fill(k.c.layer_01)
        .border(size::HAIRLINE, k.c.border_base)
        .on_drop_files(|s: &mut AppState, files, _tx| s.attach_files(files))
        .on_key_preview(AppState::slash_key)
        .child(input);
    if let Some(files) = attachment_row(state, k) {
        box_ = box_.child(files.pb(space::S2));
    }
    box_.child(bar.child(send))
}

/// The drawing's `.send`: a 26pt accent circle with a white arrow. It stays
/// the same shape when there is nothing to send, only dimmer; a box that can
/// take nothing at all greys it out.
pub fn send_button(
    key: &str,
    can_send: bool,
    enabled: bool,
    on_press: impl Fn(&mut AppState, &mut rune::Tx) + 'static,
    k: &Kit,
) -> El {
    row()
        .key(key.to_owned())
        .role("button")
        .label("送信")
        .w(26.0)
        .h(26.0)
        .min_w(26.0)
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
        .on_press_tx(on_press)
        .child(rune::icon(&icons::ARROW_UP, 14.0).color(k.c.text_contrast))
}

/// The model control in the composer's bar: the model's name and a chevron,
/// cut short before it can push the bar's right end out.
pub fn model_trigger(
    key: &str,
    label: &str,
    open: bool,
    enabled: bool,
    on_press: impl Fn(&mut AppState) + 'static,
    k: &Kit,
) -> El {
    row()
        .key(key.to_owned())
        .role("button")
        .label(format!("モデル: {label}"))
        .h(20.0)
        .px(space::S2)
        .gap(space::S1)
        .center_y()
        .shrink()
        .min_w(0.0)
        .radius(radius::R1)
        .fill(if open { k.c.pressed } else { k.c.layer_01 })
        .hover_fill(if open { k.c.pressed } else { k.c.hover })
        .hit()
        .disabled(!enabled)
        .on_press(on_press)
        .child(
            text(label.to_owned())
                .font(k.ty.small)
                .color(if enabled {
                    k.c.text_muted
                } else {
                    k.c.text_faint
                })
                .shrink()
                .min_w(0.0)
                .truncate(),
        )
        .child(rune::icon(&icons::CHEVRON_DOWN, 10.0).color(k.c.text_faint))
}

/// A model menu's rows from a node's listing: its status while there is no
/// list to choose from, otherwise one row per model with the current one
/// checked. A model whose provider has no credential is shown but cannot be
/// picked.
pub fn model_items(
    key: &str,
    listing: Option<&NodeModelsState>,
    current: Option<&str>,
    scope: &str,
    on_pick: OnPick,
) -> Vec<MenuItem> {
    let Some(models) = listing else {
        return vec![
            MenuItem::new("モデル一覧を取得できません")
                .key(format!("{key}-missing"))
                .description("ノードの接続を確認してください")
                .disabled(true),
        ];
    };
    if let Some(status) = models.status_line() {
        return vec![
            MenuItem::new(status)
                .key(format!("{key}-status"))
                .danger(matches!(models, NodeModelsState::Failed(_)))
                .disabled(true),
        ];
    }
    let listing = models.loaded().expect("status_line was None");
    listing
        .models
        .iter()
        .map(|model| {
            let value = format!("{}/{}", model.provider, model.id);
            // A menu is as wide as its widest row, so the rows carry words
            // of bounded length: the name, and the id cut to a reading width
            // (the whole id is the row's accessible name).
            let item = MenuItem::new(crate::model::truncate(&model.name, MENU_TEXT))
                .key(format!("{key}-{value}"))
                .a11y_label(format!("{} ({value})", model.name))
                .checked(current == Some(value.as_str()));
            if models.is_selectable(model) {
                let pick = on_pick.clone();
                item.description(crate::model::truncate(
                    &format!("{value} · {scope}"),
                    MENU_TEXT,
                ))
                .on_select(move |s: &mut AppState| pick(s, value.clone()))
            } else {
                item.description(crate::model::truncate(
                    &format!("{value} · 認証が未設定"),
                    MENU_TEXT,
                ))
                .disabled(true)
            }
        })
        .collect()
}

/// What a model menu does with the provider/model a row picked.
pub type OnPick = std::rc::Rc<dyn Fn(&mut AppState, String)>;

/// The characters a model menu row shows of a name or an id before it is cut:
/// about the menu's 300pt at the small type.
const MENU_TEXT: usize = 52;

/// The pickers above the box. Their fill shows only on hover and while open,
/// so at rest what lines up is their content: the folder icon stands over the
/// box's `+`, the trigger's own inset pulled back out to the box's edge.
fn toolbar(state: &AppState, composer: &NewSessionComposer, k: &Kit, layer: &mut Vec<El>) -> El {
    row()
        .key("composer-toolbar")
        .w_full()
        .pl(BOX_INSET - TRIGGER_INSET)
        .gap(space::S2)
        .center_y()
        .child(project_picker(state, composer, k, layer))
        .child(node_picker(state, composer, k, layer))
        .child(harness_picker(state, composer, k, layer))
}

fn harness_picker(
    state: &AppState,
    composer: &NewSessionComposer,
    k: &Kit,
    layer: &mut Vec<El>,
) -> El {
    let open = composer.harness_menu_open;
    let trigger = picker_trigger(
        "composer-harness-trigger",
        &composer.harness,
        dot(k.c.bg_accent),
        k.c.text_base,
        open,
        |s: &mut AppState| s.toggle_composer_harness_menu(),
        k,
    );
    let mut menu = Menu::new("composer-harness-menu")
        .label("ハーネスを選択")
        .trigger(trigger)
        .placement(Placement::BottomStart)
        .min_width(200.0)
        .open(open)
        .on_close(|s: &mut AppState| s.close_composer_menus());

    let node = composer.node_id.as_deref().and_then(|id| state.node(id));
    let choices: Vec<(String, String, bool)> = match node {
        Some(node) if !node.harnesses.is_empty() => node
            .harnesses
            .iter()
            .map(|h| (h.id.clone(), h.name.clone(), h.available))
            .collect(),
        _ => vec![
            ("pi".to_owned(), "Pi (built-in)".to_owned(), true),
            ("dsh".to_owned(), "DSH (ACP)".to_owned(), true),
            ("agy".to_owned(), "Antigravity (ACP)".to_owned(), true),
            ("claude".to_owned(), "Claude Code (ACP)".to_owned(), true),
            ("custom".to_owned(), "Custom ACP".to_owned(), true),
        ],
    };

    for (id, name, available) in choices {
        let selected = composer.harness == id;
        let choice_id = id.clone();
        let mut item = MenuItem::new(name)
            .key(format!("composer-harness-{id}"))
            .checked(selected);
        if !available {
            item = item.description("未導入").disabled(true);
        } else {
            item =
                item.on_select(move |s: &mut AppState| s.set_composer_harness(choice_id.clone()));
        }
        menu = menu.item(item);
    }

    menu.build(k, layer).shrink().min_w(0.0)
}

/// A picker trigger's inner inset, the room its hover fill takes.
const TRIGGER_INSET: f32 = space::S3;

/// A picker trigger over the box: a lead mark, the current choice cut short
/// when the lane is narrow, and a chevron.
fn picker_trigger(
    key: &str,
    label: &str,
    lead: El,
    ink: rune::Color,
    open: bool,
    on_press: impl Fn(&mut AppState) + 'static,
    k: &Kit,
) -> El {
    row()
        .key(key.to_owned())
        .role("button")
        .label(label.to_owned())
        .h(size::ROW)
        .px(TRIGGER_INSET)
        .gap(space::S2)
        .center_y()
        .shrink()
        .min_w(0.0)
        .radius(radius::R1)
        .fill(if open { k.c.pressed } else { k.c.page })
        .hover_fill(if open { k.c.pressed } else { k.c.hover })
        .on_press(on_press)
        .child(lead)
        .child(
            text(label.to_owned())
                .font(k.ty.ui)
                .color(ink)
                .shrink()
                .min_w(0.0)
                .truncate(),
        )
        .child(rune::icon(&icons::CHEVRON_DOWN, 12.0).color(k.c.text_faint))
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
    let trigger = picker_trigger(
        "composer-project-trigger",
        &label,
        rune::icon(&icons::FOLDER, 13.0).color(k.c.text_muted),
        k.c.text_base,
        open,
        |s: &mut AppState| s.toggle_composer_project_menu(),
        k,
    );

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

    // The menu wraps its trigger in an anchor of its own; that wrapper is
    // what the bar lays out, so it is the one that has to give way.
    menu.build(k, layer).shrink().min_w(0.0)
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
    let trigger = picker_trigger(
        "composer-node-trigger",
        &label,
        dot(if online {
            k.c.success.fg
        } else {
            k.c.text_faint
        }),
        if online {
            k.c.text_base
        } else {
            k.c.text_muted
        },
        open,
        |s: &mut AppState| s.toggle_composer_node_menu(),
        k,
    );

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
                .description("ローカルノードを起動してください")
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

    // The menu wraps its trigger in an anchor of its own; that wrapper is
    // what the bar lays out, so it is the one that has to give way.
    menu.build(k, layer).shrink().min_w(0.0)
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

    let send = if composer.creating {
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
        send_button(
            "composer-send-button",
            can_send,
            enabled,
            |s: &mut AppState, tx| s.send_composer(tx),
            k,
        )
    };

    let input = TextArea::new(&state.draft)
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
        .min_h(76.0);
    message_box(
        state,
        "composer-send",
        input,
        model_picker(state, composer, k, layer),
        send,
        k,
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
    let node = composer.node_id.as_deref().and_then(|id| state.node(id));
    let Some(node) = node else {
        return model_trigger(
            "composer-model-trigger",
            "ノード未選択",
            false,
            false,
            |_: &mut AppState| {},
            k,
        );
    };
    let listing = state.node_models_of(&node.node_id);
    let label = match (&composer.model, listing) {
        (Some(model), _) => model.clone(),
        (None, Some(NodeModelsState::Loaded(listing))) => match listing.default_reference() {
            Some(default) => format!("{default}（デフォルト）"),
            None => "デフォルト".to_owned(),
        },
        (None, _) => "デフォルト".to_owned(),
    };
    let open = composer.model_menu_open && node.online;
    let trigger = model_trigger(
        "composer-model-trigger",
        &label,
        open,
        node.online && state.ws_ready(),
        |s: &mut AppState| s.toggle_composer_model_menu(),
        k,
    );

    let mut menu = Menu::new("composer-model-menu")
        .label("初回ターンのモデルを選択")
        .trigger(trigger)
        .placement(Placement::TopStart)
        .min_width(MODEL_MENU_WIDTH)
        .open(open)
        .on_close(|s: &mut AppState| s.close_composer_menus());
    // The node default is the value an absent choice means; it is offered
    // only when there is a list to choose from at all.
    if listing.is_some_and(|models| models.status_line().is_none()) {
        menu = menu
            .item(
                MenuItem::new("ノードのデフォルトに従う")
                    .key("composer-model-default")
                    .description("ノード設定の既定モデルで開始")
                    .checked(composer.model.is_none())
                    .on_select(|s: &mut AppState| s.set_composer_model(None)),
            )
            .separator();
    }
    for item in model_items(
        "composer-model",
        listing,
        composer.model.as_deref(),
        "初回ターンのみに適用",
        std::rc::Rc::new(|s: &mut AppState, value: String| s.set_composer_model(Some(value))),
    ) {
        menu = menu.item(item);
    }
    // The menu wraps its trigger in an anchor of its own; that wrapper is
    // what the bar lays out, so it is the one that has to give way.
    menu.build(k, layer).shrink().min_w(0.0)
}

/// The width the model menus open at: wide enough for a provider/model id on
/// its description line.
const MODEL_MENU_WIDTH: f32 = 300.0;

/// The chat composer's model picker: the session's model, and a menu of the
/// owning node's models over the box. A press switches the session's model;
/// the switch rides the standard `session/set_config_option`, so the change
/// lands in the record like any other. While a turn runs the node would
/// refuse it, so the trigger is disabled. Reopening re-reads the list, so a
/// credential added meanwhile shows without a restart.
pub fn chat_model_picker(
    state: &AppState,
    data: &crate::model::SessionData,
    k: &Kit,
    layer: &mut Vec<El>,
) -> El {
    let model = data
        .model
        .clone()
        .unwrap_or_else(|| "モデル不明".to_owned());
    let session_id = data.summary.session_id.clone();
    let open = state.model_picker_open.as_deref() == Some(session_id.as_str());
    let enabled = !data.is_running() && !data.closed && state.ws_ready();
    let toggle = session_id.clone();
    let trigger = model_trigger(
        "model-picker-button",
        &model,
        open,
        enabled,
        move |s: &mut AppState| {
            if s.model_picker_open.as_deref() == Some(toggle.as_str()) {
                s.model_picker_open = None;
            } else {
                s.model_picker_open = Some(toggle.clone());
                if let Some(node_id) = s.model_picker_node() {
                    s.request_node_models(node_id);
                }
            }
        },
        k,
    );
    let listing = state.node_models_of(&data.summary.node_id);
    let mut menu = Menu::new("model-picker")
        .label("このセッションのモデルを選択")
        .trigger(trigger)
        .placement(Placement::TopStart)
        .min_width(MODEL_MENU_WIDTH)
        .open(open && enabled)
        .on_close(|s: &mut AppState| s.model_picker_open = None);
    for item in model_items(
        "model-picker",
        listing,
        data.model.as_deref(),
        "このセッションに適用",
        std::rc::Rc::new(|s: &mut AppState, value: String| s.set_session_model(value)),
    ) {
        menu = menu.item(item);
    }
    // The menu wraps its trigger in an anchor of its own; that wrapper is
    // what the bar lays out, so it is the one that has to give way.
    menu.build(k, layer).shrink().min_w(0.0)
}

/// The files the next prompt will carry, as chips the user can take back off.
/// This is the visible half of `@path`: the prompt itself gets Pi's own
/// `<file name="…">` block or an image block. Nothing is drawn when there is
/// nothing attached, so the box keeps its own spacing.
pub fn attachment_row(state: &AppState, k: &Kit) -> Option<El> {
    if state.attachments.is_empty() {
        return None;
    }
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
                .pl(space::S2)
                .pr(space::S1)
                .gap(space::S1)
                .center_y()
                .shrink()
                .min_w(0.0)
                .max_w(ATTACHMENT_MAX)
                .radius(radius::R1)
                .fill(k.c.layer_03)
                .child(rune::icon(&icons::PAPERCLIP, 11.0).color(k.c.text_muted))
                .child(
                    text(attachment.name.clone())
                        .font(k.ty.small)
                        .color(k.c.text_base)
                        .shrink()
                        .min_w(0.0)
                        .truncate(),
                )
                .child(
                    row()
                        .key(format!("attachment-remove-{index}"))
                        .role("button")
                        .label(format!("{} を外す", attachment.name))
                        .w(16.0)
                        .h(16.0)
                        .min_w(16.0)
                        .center()
                        .radius(radius::R1)
                        .hover_fill(k.c.hover)
                        .hit()
                        .on_press(move |s: &mut AppState| s.remove_attachment(index))
                        .child(text("×").font(k.ty.small).color(k.c.text_faint)),
                ),
        );
    }
    Some(chips)
}

/// A chip never takes more than this, so one long file name cannot push the
/// others out of the row.
const ATTACHMENT_MAX: f32 = 240.0;

/// The microphone beside the attach button. Its shape says what a press will
/// do: start listening, stop, or wait for the model; it is absent only when
/// the person turned voice input off.
pub fn voice_button(state: &AppState, k: &Kit) -> Option<El> {
    if !state.settings.voice_enabled {
        return None;
    }
    let closed = state.screen == crate::app::Screen::Session
        && state.selected_data().is_some_and(|data| data.closed);
    Some(match state.voice_ui.status {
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
    })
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
    Some(composer_note("voice-status", &message, color, k))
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
///
/// It sits over the box it completes and never grows past a third of the
/// window: a long list scrolls, the keyboard's row kept in view. Rows are
/// inset as the box's own contents are, so the command starts over the text.
pub fn slash_menu(state: &AppState, k: &Kit) -> Option<El> {
    state.slash_prefix()?;
    let candidates = state.slash_candidates();
    let selected = state.slash_selected();
    let head = row()
        .w_full()
        .h(24.0)
        .px(BOX_INSET)
        .gap(space::S3)
        .center_y()
        .border_sides([0.0, 0.0, size::HAIRLINE, 0.0], k.c.border_muted)
        .child(
            text("/ コマンド")
                .font(k.ty.small)
                .color(k.c.text_faint)
                .min_w(0.0),
        )
        .child(spacer())
        .child(
            text("↑↓ 選択 · Tab/Enter 決定 · Esc 閉じる")
                .font(k.ty.small)
                .color(k.c.text_faint)
                .shrink()
                .min_w(0.0)
                .truncate(),
        );
    let mut list = col().key("slash-rows").w_full().gap(0.0);
    if candidates.is_empty() {
        let loaded = state
            .selected_data()
            .is_some_and(|data| data.commands_loaded);
        list = list.child(
            row().w_full().h(size::ROW).px(BOX_INSET).center_y().child(
                text(if loaded {
                    "一致するコマンドがありません".to_owned()
                } else {
                    "一致するコマンドがありません（ノードのコマンドはまだ届いていません）"
                        .to_owned()
                })
                .font(k.ty.small)
                .color(k.c.text_muted)
                .shrink()
                .min_w(0.0)
                .truncate(),
            ),
        );
    }
    for (index, command) in candidates.iter().enumerate() {
        let name = command.name.clone();
        let mut item = row()
            .key(format!("slash-command:{}", command.name))
            .role("button")
            .label(format!("/{} {}", command.name, command.description))
            .w_full()
            .h(size::ROW)
            .px(BOX_INSET)
            .gap(space::S3)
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
                    .color(k.c.text_base)
                    .shrink()
                    .min_w(0.0)
                    .truncate(),
            )
            .child(spacer());
        if !command.description.is_empty() {
            item = item.child(
                text(command.description.clone())
                    .font(k.ty.small)
                    .color(k.c.text_muted)
                    .shrink()
                    .min_w(0.0)
                    .truncate(),
            );
        }
        if let Some(source) = command.source_label() {
            item = item.child(text(source).font(k.ty.small).color(k.c.text_faint));
        }
        list = list.child(item);
    }
    Some(
        col()
            .key("slash-menu")
            .w_full()
            .max_h(SLASH_MENU_MAX)
            .clip_rounded(radius::R2)
            .radius(radius::R2)
            .fill(k.c.layer_02)
            .border(size::HAIRLINE, k.c.border_base)
            .child(head)
            .child(
                col()
                    .key("slash-scroll")
                    .w_full()
                    .shrink()
                    .min_h(0.0)
                    .scroll(rune::ScrollSpec::default())
                    .child(list),
            ),
    )
}

/// The slash menu's ceiling: the header and eight rows. Past that the list
/// scrolls, so the transcript above keeps its room.
const SLASH_MENU_MAX: f32 = 24.0 + size::ROW * 8.0 + size::HAIRLINE * 2.0;
