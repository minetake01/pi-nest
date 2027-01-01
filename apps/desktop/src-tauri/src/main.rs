#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod link;
mod node;
mod program;

use serde_json::{json, Value};
use tauri::menu::{Menu, MenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::webview::{PermissionKind, PermissionResponse};
use tauri::{AppHandle, Emitter, Manager, State, WindowEvent};
use tauri_plugin_notification::{ActionPerformed, NotificationExt};

use link::Link;
use node::LocalNode;

/// Connects to the Hub, or tells what this GUI has to do first. The node of this
/// PC serves the Hub the window is connected to, and works while that is away.
#[tauri::command]
async fn connect(
    app: AppHandle,
    link: State<'_, Link>,
    node: State<'_, LocalNode>,
    url: String,
) -> Result<Value, String> {
    let state = link.call(&app, "connect", json!({ "url": url, "node": node.name().is_some() })).await?;
    if state["state"] == "connected" {
        let hub = format!("{} {}", state["hub"], state["hub_url"]);
        node.serve(&app, &link, hub).await;
    }
    Ok(state)
}

/// Starts the node of this PC again after it stopped by itself.
#[tauri::command]
async fn restart_node(app: AppHandle, link: State<'_, Link>, node: State<'_, LocalNode>) -> Result<(), String> {
    node.restart(&app, &link).await;
    Ok(())
}

/// Everything else the screens ask of the Hub, the PCs and this GUI's key.
#[tauri::command]
async fn link_call(app: AppHandle, link: State<'_, Link>, method: String, params: Value) -> Result<Value, String> {
    link.call(&app, &method, params).await
}

/// Under this name a notification carries the session it tells of.
const SESSION: &str = "session_id";

/// Tells the person something they do not see in front of them. The window and
/// the session open there decide, so a notification never repeats what is open,
/// unless nobody has used the window for a while (`away`).
#[tauri::command]
fn notify(
    app: AppHandle,
    title: String,
    body: String,
    session_id: String,
    open_session: Option<String>,
    away: bool,
) -> Result<(), String> {
    if let Some(window) = app.get_webview_window("main") {
        let focused = window.is_focused().unwrap_or(false);
        let visible = window.is_visible().unwrap_or(false);
        let minimized = window.is_minimized().unwrap_or(false);
        if !should_notify(away, focused, visible, minimized, &session_id, open_session.as_deref()) {
            return Ok(());
        }
    }
    app.notification()
        .builder()
        .title(title)
        .body(body)
        .extra(SESSION, session_id)
        .show()
        .map_err(|error| error.to_string())
}

fn should_notify(
    away: bool,
    focused: bool,
    visible: bool,
    minimized: bool,
    session_id: &str,
    open_session: Option<&str>,
) -> bool {
    // In front, only what belongs to the session open there is already seen.
    away || !(focused && visible && !minimized) || open_session != Some(session_id)
}

/// The session of a notification that was clicked.
fn clicked_session(action: &ActionPerformed) -> Option<&str> {
    action.notification()?.extra().get(SESSION)?.as_str()
}

/// Opens an authorization URL in the system browser. The URL only carries the
/// OAuth start parameters; the management key stays in the node.
#[tauri::command]
fn open_url(url: String) -> Result<(), String> {
    let scheme = tauri::Url::parse(&url)
        .map_err(|error| error.to_string())?
        .scheme()
        .to_owned();
    if scheme != "https" && scheme != "http" {
        return Err(format!("ブラウザで開けない URL です: {scheme}"));
    }
    // Not `cmd /c start`: cmd would cut the URL at its first `&`.
    #[cfg(target_os = "windows")]
    let spawned = std::process::Command::new("rundll32")
        .args(["url.dll,FileProtocolHandler", &url])
        .spawn();
    #[cfg(target_os = "macos")]
    let spawned = std::process::Command::new("open").arg(&url).spawn();
    #[cfg(all(unix, not(target_os = "macos")))]
    let spawned = std::process::Command::new("xdg-open").arg(&url).spawn();
    spawned.map(|_| ()).map_err(|error| error.to_string())
}

/// Development launchers pass a throwaway Hub on the command line so a dev run
/// never needs the real one.
#[derive(Default)]
struct LaunchOptions {
    hub_url: String,
    setup_code: String,
    no_node: bool,
}

impl LaunchOptions {
    fn read() -> Self {
        let mut options = Self {
            no_node: std::env::var_os("POD_HARNESS_NO_NODE").is_some_and(|value| !value.is_empty()),
            ..Self::default()
        };
        let mut args = std::env::args().skip(1);
        while let Some(arg) = args.next() {
            match arg.as_str() {
                "--hub-url" => options.hub_url = args.next().unwrap_or_default(),
                "--setup-code" => options.setup_code = args.next().unwrap_or_default(),
                "--no-node" => options.no_node = true,
                _ => {}
            }
        }
        options
    }
}

/// `localNodeId` is null when this app runs no node.
#[tauri::command]
async fn startup(
    app: AppHandle,
    link: State<'_, Link>,
    options: State<'_, LaunchOptions>,
    node: State<'_, LocalNode>,
) -> Result<Value, String> {
    let status = link.call(&app, "status", json!({})).await?;
    let hub_url = match options.hub_url.as_str() {
        "" => status["hub_url"].as_str().unwrap_or_default(),
        given => given,
    };
    Ok(json!({ "hubUrl": hub_url, "setupCode": options.setup_code, "localNodeId": node.name() }))
}

/// Writes the backup codes where the user chose in the save dialog.
#[tauri::command]
fn write_text(path: String, text: String) -> Result<(), String> {
    std::fs::write(&path, text).map_err(|error| format!("{path} に書き込めません: {error}"))
}

fn show_window(app: &AppHandle) {
    if let Some(window) = app.get_webview_window("main") {
        let _ = window.unminimize();
        let _ = window.show();
        let _ = window.set_focus();
    }
}

fn add_tray(app: &tauri::App) -> tauri::Result<()> {
    let open = MenuItem::with_id(app, "open", "Pod Harness を開く", true, None::<&str>)?;
    let quit = MenuItem::with_id(app, "quit", "終了", true, None::<&str>)?;
    TrayIconBuilder::new()
        .icon(app.default_window_icon().expect("the bundle has an icon").clone())
        .tooltip("Pod Harness")
        .menu(&Menu::with_items(app, &[&open, &quit])?)
        .show_menu_on_left_click(false)
        .on_menu_event(|app, event| match event.id().as_ref() {
            "open" => show_window(app),
            "quit" => app.exit(0),
            _ => {}
        })
        .on_tray_icon_event(|tray, event| {
            if let TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                show_window(tray.app_handle());
            }
        })
        .build(app)?;
    Ok(())
}

fn main() {
    let options = LaunchOptions::read();
    let mut context = tauri::generate_context!();
    if cfg!(debug_assertions) {
        // Its own identity, or an installed Pod Harness in the tray would take over
        // the launch of a development build.
        context.config_mut().identifier.push_str(".dev");
    }
    tauri::Builder::default()
        // First, so that a second launch ends before it sets anything up.
        .plugin(tauri_plugin_single_instance::init(|app, _, _| show_window(app)))
        .plugin(tauri_plugin_dialog::init())
        .plugin(tauri_plugin_notification::init())
        .manage(Link::default())
        .manage(LocalNode::new(!options.no_node))
        .manage(options)
        .setup(|app| {
            add_tray(app)?;
            // A click on a notification brings the window forward, like the tray does,
            // and opens the session it tells of.
            let handle = app.handle().clone();
            let _ = app.notification().on_action(move |action| {
                if action.action_id() == "tap" {
                    show_window(&handle);
                    if let Some(session) = clicked_session(action) {
                        let _ = handle.emit("open-session", session);
                    }
                }
            });
            Ok(())
        })
        // The page is this app's own and listens only after a press on its
        // microphone button, so the webview need not ask once more.
        .on_permission_request(|_, kind| match kind {
            PermissionKind::Microphone => PermissionResponse::Allow,
            _ => PermissionResponse::Default,
        })
        .on_window_event(|window, event| {
            // Closing puts the window away in the tray; the node works on.
            if let WindowEvent::CloseRequested { api, .. } = event {
                api.prevent_close();
                let _ = window.hide();
            }
        })
        .invoke_handler(tauri::generate_handler![
            connect,
            link_call,
            notify,
            open_url,
            restart_node,
            startup,
            write_text
        ])
        .build(context)
        .expect("error while building Pod Harness desktop")
        .run(|app, event| {
            // The process exits without dropping its state, so the node is
            // stopped here.
            if let tauri::RunEvent::Exit = event {
                tauri::async_runtime::block_on(app.state::<LocalNode>().stop());
            }
        });
}

#[cfg(test)]
mod tests {
    use super::{clicked_session, should_notify, SESSION};
    use serde_json::json;
    use tauri_plugin_notification::{ActionPerformed, NotificationData};

    fn click(notification: serde_json::Value) -> ActionPerformed {
        serde_json::from_value(json!({ "actionId": "tap", "inputValue": null, "notification": notification })).unwrap()
    }

    #[test]
    fn a_click_names_the_session_the_notification_tells_of() {
        // As the plugin reports it: everything the notification was made of.
        let mut shown = serde_json::to_value(NotificationData::default()).unwrap();
        assert_eq!(clicked_session(&click(shown.clone())), None);
        shown["extra"] = json!({ SESSION: "a" });
        assert_eq!(clicked_session(&click(shown)), Some("a"));
    }

    #[test]
    fn what_the_open_session_says_is_told_when_nobody_is_there() {
        assert!(should_notify(true, true, true, false, "a", Some("a")));
    }

    #[test]
    fn what_the_open_session_says_in_front_is_not_told() {
        assert!(!should_notify(false, true, true, false, "a", Some("a")));
    }

    #[test]
    fn another_session_is_told_even_in_front() {
        assert!(should_notify(false, true, true, false, "b", Some("a")));
        assert!(should_notify(false, true, true, false, "a", None));
    }

    #[test]
    fn away_or_hidden_in_the_tray_is_told() {
        assert!(should_notify(false, false, true, false, "a", Some("a")));
        assert!(should_notify(false, true, false, false, "a", Some("a")));
        assert!(should_notify(false, true, true, true, "a", Some("a")));
        assert!(should_notify(false, false, false, true, "a", Some("a")));
    }
}
