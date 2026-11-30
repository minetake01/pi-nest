#![cfg_attr(
    all(windows, not(debug_assertions), not(feature = "visual-testing")),
    windows_subsystem = "windows"
)]

mod app;
mod config;
mod desktop;
mod fixtures;
mod local_node;
mod model;
mod net;
mod protocol;
mod run_mode;
mod view;

use std::time::Duration;

use rune::{App, AppSpec, ColorScheme, WindowOptions};

const INSTANCE_ID: &str = "dev.pinest.gui";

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
    let mode = run_mode::RunMode::detect();

    // These run before any window, tray or child process exists. Naming the
    // scheme first keeps a later `--hub-url http://...` from being mistaken for
    // a URL launch instead of a plain reopen.
    if mode.single_instance() {
        rune::url_schemes(["pinest"]);
        if !rune::single_instance(INSTANCE_ID) {
            return;
        }
    }

    rune::text::set_language(Some("ja"));
    rune::labels::set_locale("ja");

    let startup = config::load_startup();
    let mut spec = AppSpec::new(
        "PiNest",
        (1280.0, 820.0),
        || unreachable!("App::init supplies the real state"),
        view::view,
    );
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

    let (tray, tray_error) = if mode.tray() {
        match desktop::create(handle.clone()) {
            Ok(tray) => (Some(tray), None),
            Err(error) => {
                eprintln!("pinest-gui: tray unavailable: {error}");
                (
                    None,
                    Some(format!(
                        "トレイを作成できませんでした。ウィンドウを閉じると終了します: {error}"
                    )),
                )
            }
        }
    } else {
        (None, None)
    };
    let tray_available = tray.is_some();

    let state_handle = handle.clone();
    let ready = handle.clone();
    let mut app =
        app.init(move || app::AppState::new(startup, mode, state_handle, tray, tray_error));
    if tray_available {
        app = app.keep_running().release_gpu_when_closed();
        if mode.start_minimized() {
            app = app.windowless();
        }
    }
    app.on_ready(move |_| {
        ready.update(|state, tx| state.on_ready(tx));
    })
    .on_reopen(app::AppState::on_reopen)
    .on_close(app::AppState::on_close)
    .settle_ready(Duration::from_secs(20), |state| state.is_settled())
    .on_quit(app::AppState::on_quit)
    .run();
}
