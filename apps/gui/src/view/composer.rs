//! The composer screen: the main pane itself when no session is open.
//!
//! A new session begins with its first message, not with a form. The screen
//! asks two things — where the session runs (node, then project, path, or
//! nowhere) and what to send — and both answers leave in one press of 送信.
//! The draft is the same `TextEdit` the session composer holds, so what was
//! typed before creating survives into the first turn.

use rune::{El, col, row, spacer, text};
use rune_kit::{Button, ButtonVariant, Kit, TextArea, TextInput};

use crate::app::{AppState, ComposerTarget, NewSessionComposer};
use crate::model::short_id;
use crate::tokens::{radius, size, space};

pub fn body(state: &AppState, k: &Kit) -> El {
    let Some(composer) = &state.new_session else {
        return rune::el().h(0.0);
    };
    let mut pane = col()
        .key("composer-screen")
        .w_full()
        .h_full()
        .min_h(0.0)
        .fill(k.c.page);

    let mut header = row()
        .key("composer-header")
        .window_drag()
        .w_full()
        .h(size::HEAD)
        .px(space::S5)
        .center_y()
        .fill(k.c.bg_base)
        .child(
            text("新規セッション")
                .font(k.ty.ui_medium)
                .color(k.c.text_base),
        );
    // The header is the title bar; give the caption buttons their room.
    header = header.child(spacer());
    pane = pane
        .child(header)
        .child(
            col()
                .key("composer-body")
                .w(crate::tokens::measure::CHAT)
                .grow(1.0)
                .min_h(0.0)
                .px(space::S5)
                .pt(space::S5)
                .gap(space::S5)
                .child(node_section(state, composer, k))
                .child(target_section(state, composer, k)),
        )
        .child(send_section(state, composer, k));
    pane
}

fn node_section(state: &AppState, composer: &NewSessionComposer, k: &Kit) -> El {
    let section = col()
        .key("composer-nodes")
        .w_full()
        .gap(space::S2)
        .child(text("ノード").font(k.ty.small_medium).color(k.c.text_muted));
    if state.nodes.is_empty() {
        return section.child(note(
            "Hub に登録されたノードがありません。pi-node を起動してください。",
            k,
        ));
    }
    let mut rows = row().w_full().gap(space::S2).flex_wrap();
    for node in &state.nodes {
        let selected = composer.node_id.as_deref() == Some(node.node_id.as_str());
        let node_id = node.node_id.clone();
        let mut chip = row()
            .key(format!("composer-node-{}", node.node_id))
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
                    if let Some(composer) = s.new_session.as_mut() {
                        composer.node_id = Some(node_id.clone());
                        composer.error = None;
                    }
                });
        }
        rows = rows.child(chip);
    }
    section.child(rows)
}

fn target_section(state: &AppState, composer: &NewSessionComposer, k: &Kit) -> El {
    let mut section = col().key("composer-target").w_full().gap(space::S2).child(
        text("プロジェクト")
            .font(k.ty.small_medium)
            .color(k.c.text_muted),
    );

    let none_selected = composer.target == ComposerTarget::None;
    section = section.child(
        row()
            .key("composer-target-none")
            .role("radio")
            .label("プロジェクトなし")
            .checked(none_selected)
            .w_full()
            .h(size::ROW)
            .px(space::S3)
            .gap(space::S2)
            .center_y()
            .radius(radius::R1)
            .fill(if none_selected {
                k.c.pressed
            } else {
                k.c.layer_02
            })
            .border(
                size::HAIRLINE,
                if none_selected {
                    k.c.border_focus
                } else {
                    k.c.border_base
                },
            )
            .hover_fill(if none_selected {
                k.c.pressed
            } else {
                k.c.hover
            })
            .on_press(|s: &mut AppState| set_target(s, ComposerTarget::None))
            .child(text("プロジェクトなし").font(k.ty.ui).color(k.c.text_base))
            .child(spacer())
            .child(
                text("専用の一時ディレクトリで開始")
                    .font(k.ty.small)
                    .color(k.c.text_faint),
            ),
    );

    if let Some(node_id) = composer.node_id.clone()
        && let Some(node) = state.node(&node_id)
    {
        for project in node.projects.iter().filter(|p| p.local_path.is_some()) {
            let selected = composer.target == ComposerTarget::Project(project.project_id.clone());
            let name = state
                .project_name(Some(&project.project_id))
                .unwrap_or_else(|| short_id(&project.project_id));
            let path = project.local_path.clone().unwrap_or_default();
            let project_id = project.project_id.clone();
            section = section.child(
                row()
                    .key(format!("composer-project-{}", project.project_id))
                    .role("radio")
                    .label(name.clone())
                    .checked(selected)
                    .w_full()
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
                    .hover_fill(if selected { k.c.pressed } else { k.c.hover })
                    .on_press(move |s: &mut AppState| {
                        set_target(s, ComposerTarget::Project(project_id.clone()))
                    })
                    .child(text(name).font(k.ty.ui).color(k.c.text_base))
                    .child(spacer())
                    .child(
                        text(path)
                            .font(k.ty.small)
                            .color(k.c.text_faint)
                            .shrink()
                            .truncate(),
                    ),
            );
        }
    }

    let path_selected = matches!(composer.target, ComposerTarget::Path(_));
    let mut path_row = row()
        .key("composer-target-path")
        .role("radio")
        .label("パスを指定")
        .checked(path_selected)
        .w_full()
        .gap(space::S2)
        .center_y();
    path_row = path_row
        .h(size::ROW)
        .px(space::S3)
        .radius(radius::R1)
        .fill(if path_selected {
            k.c.pressed
        } else {
            k.c.layer_02
        })
        .border(
            size::HAIRLINE,
            if path_selected {
                k.c.border_focus
            } else {
                k.c.border_base
            },
        )
        .hover_fill(if path_selected {
            k.c.pressed
        } else {
            k.c.hover
        })
        .on_press(|s: &mut AppState| set_target(s, ComposerTarget::Path(String::new())))
        .child(text("パスを指定").font(k.ty.ui).color(k.c.text_base));
    if path_selected {
        path_row = path_row.child(
            TextInput::new(state.composer_path())
                .placeholder("ノード上の絶対パス（例: C:\\work\\pinest）")
                .on_edit(|s: &mut AppState| s.composer_path_mut())
                .build(k)
                .key("composer-path-input")
                .grow(1.0),
        );
    }
    section.child(path_row)
}

fn send_section(state: &AppState, composer: &NewSessionComposer, k: &Kit) -> El {
    let can_send = !composer.creating && state.ws_ready();
    let mut column = col()
        .key("composer-send")
        .w(crate::tokens::measure::CHAT)
        .px(space::S5)
        .py(space::S4)
        .gap(space::S2)
        .child(
            row()
                .w_full()
                .gap(space::S3)
                .center_y()
                .child(
                    text("最初のメッセージ")
                        .font(k.ty.small_medium)
                        .color(k.c.text_muted),
                )
                .child(spacer())
                .child(
                    Button::new(if composer.creating {
                        "作成中…"
                    } else {
                        "送信"
                    })
                    .variant(ButtonVariant::Submit)
                    .disabled(!can_send || state.draft.text.trim().is_empty())
                    .on_press_tx(|s: &mut AppState, tx| s.send_composer(tx))
                    .build(k)
                    .key("composer-send-button"),
                ),
        )
        .child(
            col().w_full().child(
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
                    .min_h(64.0),
            ),
        );
    if let Some(error) = &composer.error {
        column = column.child(
            row().key("composer-error").w_full().child(
                text(error)
                    .font(k.ty.small)
                    .color(k.c.danger.fg)
                    .wrap_anywhere(),
            ),
        );
    }
    column
}

fn set_target(state: &mut AppState, target: ComposerTarget) {
    if let Some(composer) = state.new_session.as_mut() {
        composer.target = target;
        composer.error = None;
    }
}

fn note(message: &str, k: &Kit) -> El {
    text(message.to_owned())
        .font(k.ty.small)
        .color(k.c.text_faint)
}
