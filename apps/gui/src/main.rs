#![cfg_attr(
    all(windows, not(debug_assertions), not(feature = "visual-testing")),
    windows_subsystem = "windows"
)]

mod app;
mod config;
mod definitions;
mod desktop;
mod fixtures;
mod local_node;
mod model;
mod net;
mod protocol;
mod run_mode;
mod sidecar;
mod tokens;
mod view;
mod voice;

use std::time::Duration;

use rune::{App, AppSpec, ColorScheme, Titlebar, WindowOptions};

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

fn scene_settings_models(state: &mut app::AppState) {
    fixtures::apply_scene(state, "settings-models");
}

fn scene_settings_sidecar(state: &mut app::AppState) {
    fixtures::apply_scene(state, "settings-sidecar");
}

fn scene_settings_definitions(state: &mut app::AppState) {
    fixtures::apply_scene(state, "settings-definitions");
}

fn scene_settings_auth(state: &mut app::AppState) {
    fixtures::apply_scene(state, "settings-auth");
}

fn scene_settings_voice(state: &mut app::AppState) {
    fixtures::apply_scene(state, "settings-voice");
}

fn scene_settings_voice_cloud(state: &mut app::AppState) {
    fixtures::apply_scene(state, "settings-voice-cloud");
}

fn scene_settings_session_monitor(state: &mut app::AppState) {
    fixtures::apply_scene(state, "settings-session-monitor");
}

fn scene_settings_session_monitor_error(state: &mut app::AppState) {
    fixtures::apply_scene(state, "settings-session-monitor-error");
}

fn scene_mixed(state: &mut app::AppState) {
    fixtures::apply_scene(state, "mixed");
}

fn scene_conversation(state: &mut app::AppState) {
    fixtures::apply_scene(state, "conversation");
}

fn scene_voice(state: &mut app::AppState) {
    fixtures::apply_scene(state, "voice");
}

fn scene_commands(state: &mut app::AppState) {
    fixtures::apply_scene(state, "commands");
}

fn scene_new_session(state: &mut app::AppState) {
    fixtures::apply_scene(state, "new-session");
}

fn scene_monitor(state: &mut app::AppState) {
    fixtures::apply_scene(state, "monitor");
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

fn scene_trajectory(state: &mut app::AppState) {
    fixtures::apply_scene(state, "trajectory");
}

fn scene_ops(state: &mut app::AppState) {
    fixtures::apply_scene(state, "ops");
}

fn scene_ops_memory(state: &mut app::AppState) {
    fixtures::apply_scene(state, "ops-memory");
}

fn scene_ops_memory_runner(state: &mut app::AppState) {
    fixtures::apply_scene(state, "ops-memory-runner");
}

fn scene_inbox_many(state: &mut app::AppState) {
    fixtures::apply_scene(state, "inbox-many");
}

fn scene_model_picker(state: &mut app::AppState) {
    fixtures::apply_scene(state, "model-picker");
}

fn scene_stress(state: &mut app::AppState) {
    fixtures::apply_scene(state, "stress");
}

fn scene_design(state: &mut app::AppState) {
    fixtures::apply_scene(state, "design");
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

    // The notifications need an identity before the window exists: Windows
    // groups the toasts (and the taskbar) under it, and a click that reaches a
    // closed app opens it through the same scheme.
    let identity = rune_notify::Identity::new(INSTANCE_ID, "PiNest").activation("pinest");
    if let Err(error) = rune_notify::register(&identity) {
        eprintln!("pinest-gui: notifications unavailable: {error}");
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
    spec.families = ("Noto Sans JP, Inter", "IBM Plex Mono, Noto Sans JP");
    spec.scenes = &[
        ("empty", scene_empty),
        ("settings", scene_settings),
        ("settings-models", scene_settings_models),
        ("settings-auth", scene_settings_auth),
        ("settings-voice", scene_settings_voice),
        ("settings-voice-cloud", scene_settings_voice_cloud),
        ("settings-session-monitor", scene_settings_session_monitor),
        (
            "settings-session-monitor-error",
            scene_settings_session_monitor_error,
        ),
        ("settings-sidecar", scene_settings_sidecar),
        ("settings-definitions", scene_settings_definitions),
        ("mixed", scene_mixed),
        ("conversation", scene_conversation),
        ("voice", scene_voice),
        ("commands", scene_commands),
        ("new-session", scene_new_session),
        ("monitor", scene_monitor),
        ("needs-human", scene_needs_human),
        ("streaming", scene_streaming),
        ("closed", scene_closed),
        ("long", scene_long),
        ("trajectory", scene_trajectory),
        ("ops", scene_ops),
        ("ops-memory", scene_ops_memory),
        ("ops-memory-runner", scene_ops_memory_runner),
        ("inbox-many", scene_inbox_many),
        ("design", scene_design),
        ("stress", scene_stress),
        ("model-picker", scene_model_picker),
    ];
    spec.setup = Some(|state, waker| state.setup(waker));
    spec.poll = Some(|state, now, tx| state.poll(now, tx));

    // The window has no title bar of its own: the drawing's 44pt headers are
    // the band that holds it, and Windows' caption buttons sit over their
    // right end (`chrome_insets` says how far).
    let app = App::new(spec)
        .titlebar(Titlebar::new(tokens::size::HEAD))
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

    // A click on a needs_human toast opens what it was about. It can arrive on
    // a thread of the notification library, so it goes through the handle.
    let click_handle = handle.clone();
    rune_notify::on_click(move |click| {
        let Some(session_id) = click.get("session_id").map(str::to_owned) else {
            return;
        };
        let known = session_id.clone();
        click_handle.update(move |state, tx| state.open_from_notification(known.clone(), tx));
    });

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
    .on_open_url(|state, url, tx| {
        // A toast click on a closed app comes back as a `pinest://notification/…`
        // link; the click carries the session id.
        if let Some(click) = rune_notify::click_from_url(url)
            && let Some(session_id) = click.get("session_id")
        {
            state.open_from_notification(session_id.to_owned(), tx);
        }
    })
    .on_reopen(app::AppState::on_reopen)
    .on_close(app::AppState::on_close)
    .settle_ready(Duration::from_secs(20), |state| state.is_settled())
    .on_quit(app::AppState::on_quit)
    .run();
}
