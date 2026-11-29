mod app;
mod config;
mod fixtures;
mod model;
mod net;
mod protocol;
mod view;

use std::time::Duration;

use rune::{App, AppSpec, ColorScheme, WindowOptions};

fn fonts() -> &'static [&'static [u8]] {
    let mut fonts: Vec<&'static [u8]> = rune_theme_opencode::FONTS.to_vec();
    fonts.push(include_bytes!(
        "../assets/fonts/NotoSansJP-VariableFont_wght.ttf"
    ));
    Box::leak(fonts.into_boxed_slice())
}

fn scene_empty(state: &mut app::AppState) {
    fixtures::apply_scene(state, "empty");
}

fn scene_settings(state: &mut app::AppState) {
    fixtures::apply_scene(state, "settings");
}

fn scene_mixed(state: &mut app::AppState) {
    fixtures::apply_scene(state, "mixed");
}

fn scene_conversation(state: &mut app::AppState) {
    fixtures::apply_scene(state, "conversation");
}

fn scene_new_session(state: &mut app::AppState) {
    fixtures::apply_scene(state, "new-session");
}

fn scene_proxy(state: &mut app::AppState) {
    fixtures::apply_scene(state, "proxy");
}

fn scene_needs_human(state: &mut app::AppState) {
    fixtures::apply_scene(state, "needs-human");
}

fn scene_streaming(state: &mut app::AppState) {
    fixtures::apply_scene(state, "streaming");
}

fn scene_closed(state: &mut app::AppState) {
    fixtures::apply_scene(state, "closed");
}

fn scene_long(state: &mut app::AppState) {
    fixtures::apply_scene(state, "long");
}

fn main() {
    rune::text::set_language(Some("ja"));
    rune::labels::set_locale("ja");

    let mut spec = AppSpec::new("PiNest", (1280.0, 820.0), app::AppState::new, view::view);
    spec.min_size = Some((980.0, 640.0));
    spec.fonts = fonts();
    spec.families = ("Inter, Noto Sans JP", "IBM Plex Mono, Noto Sans JP");
    spec.scenes = &[
        ("empty", scene_empty),
        ("settings", scene_settings),
        ("mixed", scene_mixed),
        ("conversation", scene_conversation),
        ("new-session", scene_new_session),
        ("proxy", scene_proxy),
        ("needs-human", scene_needs_human),
        ("streaming", scene_streaming),
        ("closed", scene_closed),
        ("long", scene_long),
    ];
    spec.setup = Some(|state, waker| state.setup(waker));
    spec.poll = Some(|state, now, tx| state.poll(now, tx));

    let app = App::new(spec)
        .color_scheme(ColorScheme::Dark)
        .window_options(WindowOptions {
            min_size: Some((980.0, 640.0)),
            ..Default::default()
        });
    let handle = app.handle();
    let ready = handle.clone();
    app.on_ready(move |_| {
        ready.update(|state, tx| state.on_ready(tx));
    })
    .settle_ready(Duration::from_secs(20), |state| state.is_settled())
    .on_quit(app::AppState::on_quit)
    .run();
}
