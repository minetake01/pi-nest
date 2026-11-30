//! System tray integration and its icon.

use rune::{AppHandle, Tray, TrayEvent, TrayIcon, TrayItem, TraySpec};

use crate::app::AppState;
use crate::local_node::LocalNodeStatus;

pub const TRAY_ID: &str = "dev.pinest.gui";

pub fn create(handle: AppHandle<AppState>) -> Result<Tray, String> {
    let spec = TraySpec::new(TRAY_ID, "PiNest", icon())
        .tooltip(tooltip(&LocalNodeStatus::Starting))
        .menu(menu(&LocalNodeStatus::Starting));
    let event_handle = handle.clone();
    Tray::new(spec, move |event| match event {
        TrayEvent::Activate { token } => match token {
            Some(token) => event_handle.activate(token),
            None => event_handle.open(),
        },
        TrayEvent::Menu(id) => match id.as_str() {
            "open" => event_handle.open(),
            "node-restart" => event_handle.update(|state, _tx| state.restart_local_node()),
            "quit" => event_handle.quit(),
            _ => {}
        },
        _ => {}
    })
    .map_err(|error| error.to_string())
}

pub fn menu(status: &LocalNodeStatus) -> Vec<TrayItem> {
    vec![
        TrayItem::action("open", "開く"),
        TrayItem::action(
            "node-status",
            format!("ローカル pi-node: {}", status.summary()),
        )
        .enabled(false),
        TrayItem::action("node-restart", "ローカル pi-node を再起動").enabled(status.can_restart()),
        TrayItem::Separator,
        TrayItem::action("quit", "完全終了"),
    ]
}

#[cfg(test)]
pub fn menu_labels(status: &LocalNodeStatus) -> Vec<String> {
    menu(status)
        .into_iter()
        .filter_map(|item| match item {
            TrayItem::Action { label, .. } => Some(label),
            _ => None,
        })
        .collect()
}

pub fn tooltip(status: &LocalNodeStatus) -> String {
    format!("PiNest — {}", status.summary())
}

/// A small, dependency-free mark: dark rounded tile, accent stem, white bowl.
pub fn icon() -> TrayIcon {
    let (width, height, rgba) = icon_rgba();
    TrayIcon::rgba(width, height, rgba)
}

fn icon_rgba() -> (u32, u32, Vec<u8>) {
    const SIZE: u32 = 32;
    let mut rgba = vec![0u8; (SIZE * SIZE * 4) as usize];
    for y in 0..SIZE {
        for x in 0..SIZE {
            let index = ((y * SIZE + x) * 4) as usize;
            if !inside_rounded_square(x, y, SIZE, 6.0) {
                continue;
            }
            rgba[index] = 24;
            rgba[index + 1] = 27;
            rgba[index + 2] = 33;
            rgba[index + 3] = 255;
        }
    }
    // Accent stem and white counters keep the mark readable at 16 px.
    for y in 7..25 {
        for x in 9..13 {
            paint(&mut rgba, SIZE, x, y, [92, 214, 196, 255]);
        }
    }
    for y in 7..18 {
        for x in 13..23 {
            let inner = (17..21).contains(&y) && x > 14;
            if !inner {
                paint(&mut rgba, SIZE, x, y, [245, 247, 250, 255]);
            }
        }
    }
    for y in 15..18 {
        for x in 14..21 {
            paint(&mut rgba, SIZE, x, y, [92, 214, 196, 255]);
        }
    }
    (SIZE, SIZE, rgba)
}

fn inside_rounded_square(x: u32, y: u32, size: u32, radius: f32) -> bool {
    let px = x as f32 + 0.5;
    let py = y as f32 + 0.5;
    let size = size as f32;
    let cx = px.clamp(radius, size - radius);
    let cy = py.clamp(radius, size - radius);
    let dx = px - cx;
    let dy = py - cy;
    dx * dx + dy * dy <= radius * radius
}

fn paint(rgba: &mut [u8], size: u32, x: u32, y: u32, color: [u8; 4]) {
    let index = ((y * size + x) * 4) as usize;
    rgba[index..index + 4].copy_from_slice(&color);
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn tray_menu_has_the_required_shape() {
        let labels = menu_labels(&LocalNodeStatus::Running {
            pid: 42,
            restarts: 1,
        });
        assert_eq!(labels[0], "開く");
        assert!(labels[1].contains("PID 42"));
        assert_eq!(labels[2], "ローカル pi-node を再起動");
        assert_eq!(labels[3], "完全終了");
    }

    #[test]
    fn restart_is_disabled_when_the_node_is_disabled() {
        let labels = menu_labels(&LocalNodeStatus::Disabled("--no-local-node".to_owned()));
        assert!(labels[1].contains("無効"));
        assert!(!LocalNodeStatus::Disabled("x".to_owned()).can_restart());
        assert!(LocalNodeStatus::Failed("boom".to_owned()).can_restart());
    }

    #[test]
    fn icon_has_exact_rgba_dimensions() {
        let (width, height, rgba) = icon_rgba();
        assert_eq!((width, height), (32, 32));
        assert_eq!(rgba.len(), 32 * 32 * 4);
        assert!(rgba.as_chunks::<4>().0.iter().any(|pixel| pixel[3] == 255));
    }
}
