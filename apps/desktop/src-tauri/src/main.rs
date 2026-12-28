#![cfg_attr(not(debug_assertions), windows_subsystem = "windows")]

mod link;
mod node;
mod program;

use base64::Engine;
use serde_json::{json, Value};
use tauri::menu::{Menu, MenuItem};
use tauri::tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent};
use tauri::webview::{PermissionKind, PermissionResponse};
use tauri::{AppHandle, Manager, State, WindowEvent};
use tauri_plugin_notification::NotificationExt;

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

/// Tells the person something while the window is not what they look at.
/// The window decides, so a notification never repeats what is already in front.
#[tauri::command]
fn notify(app: AppHandle, title: String, body: String) -> Result<(), String> {
    if let Some(window) = app.get_webview_window("main") {
        let focused = window.is_focused().unwrap_or(false);
        let visible = window.is_visible().unwrap_or(false);
        let minimized = window.is_minimized().unwrap_or(false);
        if !should_notify(focused, visible, minimized) {
            return Ok(());
        }
    }
    app.notification()
        .builder()
        .title(title)
        .body(body)
        .show()
        .map_err(|error| error.to_string())
}

fn should_notify(focused: bool, visible: bool, minimized: bool) -> bool {
    !(focused && visible && !minimized)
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
            no_node: std::env::var_os("PI_NEST_NO_NODE").is_some_and(|value| !value.is_empty()),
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

#[derive(serde::Serialize)]
struct FolderFile {
    path: String,
    content_base64: String,
}

/// Reads a folder the user picked for a Hub-managed skill. The Hub stores the
/// bytes; nodes never need a local path. Limits keep an accidental huge pick
/// from exhausting memory.
#[tauri::command]
fn read_folder(path: String) -> Result<Vec<FolderFile>, String> {
    let root = std::path::PathBuf::from(&path);
    let mut files: Vec<FolderFile> = Vec::new();
    let mut stack = vec![root.clone()];
    let mut total: u64 = 0;
    while let Some(dir) = stack.pop() {
        let entries = std::fs::read_dir(&dir).map_err(|error| error.to_string())?;
        for entry in entries {
            let entry = entry.map_err(|error| error.to_string())?;
            let kind = entry.file_type().map_err(|error| error.to_string())?;
            let entry_path = entry.path();
            if kind.is_dir() {
                stack.push(entry_path);
                continue;
            }
            if !kind.is_file() {
                continue;
            }
            let metadata = entry.metadata().map_err(|error| error.to_string())?;
            if metadata.len() > 4 * 1024 * 1024 {
                return Err(format!("ファイルが大きすぎます: {}", entry_path.display()));
            }
            total += metadata.len();
            // The Hub accepts 10MB of JSON, and base64 adds a third.
            if total > 7 * 1024 * 1024 {
                return Err("フォルダが大きすぎます（7MB まで）".to_owned());
            }
            if files.len() >= 200 {
                return Err("ファイル数が多すぎます（200 まで）".to_owned());
            }
            let bytes = std::fs::read(&entry_path).map_err(|error| error.to_string())?;
            let relative = entry_path
                .strip_prefix(&root)
                .map_err(|error| error.to_string())?;
            files.push(FolderFile {
                path: relative.to_string_lossy().replace('\\', "/"),
                content_base64: base64::engine::general_purpose::STANDARD.encode(bytes),
            });
        }
    }
    Ok(files)
}

fn show_window(app: &AppHandle) {
    if let Some(window) = app.get_webview_window("main") {
        let _ = window.unminimize();
        let _ = window.show();
        let _ = window.set_focus();
    }
}

fn add_tray(app: &tauri::App) -> tauri::Result<()> {
    let open = MenuItem::with_id(app, "open", "PiNest を開く", true, None::<&str>)?;
    let quit = MenuItem::with_id(app, "quit", "終了", true, None::<&str>)?;
    TrayIconBuilder::new()
        .icon(app.default_window_icon().expect("the bundle has an icon").clone())
        .tooltip("PiNest")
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
        // Its own identity, or an installed PiNest in the tray would take over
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
            // A click on a notification brings the window forward, like the tray does.
            let handle = app.handle().clone();
            let _ = app.notification().on_action(move |action| {
                if action.action_id() == "tap" {
                    show_window(&handle);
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
            read_folder,
            restart_node,
            startup,
            write_text
        ])
        .build(context)
        .expect("error while building PiNest desktop")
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
    use super::should_notify;

    #[test]
    fn the_window_in_front_is_not_told() {
        assert!(!should_notify(true, true, false));
    }

    #[test]
    fn away_or_hidden_in_the_tray_is_told() {
        assert!(should_notify(false, true, false));
        assert!(should_notify(true, false, false));
        assert!(should_notify(true, true, true));
        assert!(should_notify(false, false, true));
    }
}
