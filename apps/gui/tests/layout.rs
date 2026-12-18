//! Layout invariants, checked on the element tree of every scene at the
//! narrowest window the app allows, the design's own size, and a wide one.
//!
//! What a screen shows changes with its content (a title, a model id, an
//! error) and with the window; a layout that is right only for the drawing's
//! copy at 1440 is not right. These checks state what must hold for any of
//! them:
//!
//! - no two visible text runs overlap (one label drawn over another);
//! - no text is cut by a box that does not scroll (a scroll view may hide
//!   what it scrolls, along the axis it scrolls);
//! - nothing labelled sticks out of the box that holds it, outside a scroll
//!   view;
//! - the text of a one-line strip stands on the strip's middle;
//! - nothing in an overlay (a menu, a dialog) leaves the window.
//!
//! Set `PINEST_SKIP_VISUAL=1` on a machine without a D3D12/WARP adapter.

use std::collections::{BTreeSet, HashMap, HashSet};
use std::fs;
use std::path::{Path, PathBuf};
use std::process::Command;

use serde_json::Value;

const SIZES: &[(u32, u32)] = &[(980, 640), (1440, 900), (2200, 1300)];

/// Menus and dropdowns open by a press, as a person opens them: the scene,
/// then the keys pressed in order.
const PRESSES: &[(&str, &str, &[&str])] = &[
    ("session-menu", "design", &["session-menu"]),
    ("chat-model", "conversation", &["model-picker-button"]),
    ("new-project", "new-session", &["composer-project-trigger"]),
    ("new-node", "new-session", &["composer-node-trigger"]),
    ("new-model", "new-session", &["composer-model-trigger"]),
    ("stress-trajectory", "stress", &["tab-trajectory"]),
    ("ops-nodes", "ops", &["ops-tab:ノード"]),
    ("ops-memory-runner-tab", "ops", &["ops-tab:Memory Runner"]),
    ("commands-open", "commands", &[]),
];

fn binary() -> &'static str {
    env!("CARGO_BIN_EXE_pinest-gui")
}

fn temp_dir() -> PathBuf {
    // Keep scratch files inside the checkout: target/tmp is writable even
    // when the system temp directory is not.
    let dir = Path::new(env!("CARGO_MANIFEST_DIR"))
        .join("target")
        .join("tmp")
        .join(format!("pinest-layout-{}", std::process::id()));
    let _ = fs::remove_dir_all(&dir);
    fs::create_dir_all(&dir).expect("create test directory");
    dir
}

fn scenes() -> Vec<String> {
    let output = Command::new(binary())
        .arg("--list-scenes")
        .output()
        .expect("list scenes");
    String::from_utf8_lossy(&output.stdout)
        .split_whitespace()
        .map(str::to_owned)
        .collect()
}

fn render(dir: &Path, name: &str, scene: &str, presses: &[&str], size: (u32, u32)) -> Value {
    let tree = dir.join(format!("{name}-{}x{}.json", size.0, size.1));
    let mut command = Command::new(binary());
    command
        .current_dir(env!("CARGO_MANIFEST_DIR"))
        .env_remove("PI_NEST_HUB_URL")
        .env_remove("PI_NEST_UI_TOKEN")
        .env("RUNE_SYSTEM_FONTS", "off")
        .env("PI_NEST_DATA_DIR", dir.join("data"))
        .args([
            "--tree",
            tree.to_str().expect("tree path"),
            "--scene",
            scene,
        ])
        .args(["--size", &format!("{}x{}", size.0, size.1)])
        .args(["--scale", "1", "--theme", "dark"]);
    if presses.is_empty() {
        command.arg("--settle");
    } else {
        let events: Vec<Value> = presses
            .iter()
            .enumerate()
            .map(|(index, key)| {
                serde_json::json!({ "t": 0.3 + index as f64 * 0.4, "type": "click", "key": key })
            })
            .collect();
        let script = dir.join(format!("{name}.script.json"));
        fs::write(&script, serde_json::to_vec(&events).expect("script")).expect("write script");
        let at = 0.3 + presses.len() as f64 * 0.4 + 0.6;
        command
            .args(["--script", script.to_str().expect("script path")])
            .args(["--at", &at.to_string()]);
    }
    let output = command.output().expect("run pinest-gui");
    assert!(
        output.status.success(),
        "{name} at {size:?} failed: {}",
        String::from_utf8_lossy(&output.stderr)
    );
    serde_json::from_slice(&fs::read(&tree).expect("tree exists")).expect("tree JSON")
}

#[derive(Clone)]
struct Element {
    path: String,
    key: Option<String>,
    role: String,
    text: Option<String>,
    rect: [f32; 4],
    visible: bool,
}

fn elements(tree: &Value) -> Vec<Element> {
    tree["elements"]
        .as_array()
        .expect("elements")
        .iter()
        .map(|e| {
            let rect: Vec<f32> = e["rect"]
                .as_array()
                .expect("rect")
                .iter()
                .map(|v| v.as_f64().expect("number") as f32)
                .collect();
            let opacity =
                e["opacity"].as_f64().unwrap_or(1.0) * e["layerOpacity"].as_f64().unwrap_or(1.0);
            Element {
                path: e["path"].as_str().expect("path").to_owned(),
                key: e["key"].as_str().map(str::to_owned),
                role: e["role"].as_str().unwrap_or("").to_owned(),
                text: e["text"]
                    .as_str()
                    .filter(|t| !t.trim().is_empty())
                    .map(str::to_owned),
                rect: [rect[0], rect[1], rect[2], rect[3]],
                visible: opacity > 0.01 && rect[2] > 0.5 && rect[3] > 0.5,
            }
        })
        .collect()
}

fn scroll_keys(node: &Value, out: &mut HashSet<String>) {
    if node["role"] == "scroll-view"
        && let Some(key) = node["key"].as_str()
    {
        out.insert(key.to_owned());
    }
    if let Some(children) = node["children"].as_array() {
        for child in children {
            scroll_keys(child, out);
        }
    }
}

fn parent(path: &str) -> &str {
    path.rsplit_once('/').map(|(p, _)| p).unwrap_or("")
}

fn ancestors(path: &str) -> impl Iterator<Item = &str> {
    path.match_indices('/').map(move |(i, _)| &path[..i])
}

/// The overlay an element belongs to: the kit root's child it sits under.
fn layer(path: &str) -> &str {
    let mut parts = path.split('/');
    match (parts.next(), parts.next(), parts.next()) {
        (Some(_), Some("kit-root"), Some(layer)) => layer,
        _ => "",
    }
}

fn label(e: &Element) -> String {
    e.key.clone().unwrap_or_else(|| {
        let mut parts: Vec<&str> = e.path.rsplit('/').take(2).collect();
        parts.reverse();
        parts.join("/")
    })
}

/// What clips: a scroll view, which may hide content along the axis it
/// scrolls, and any box with a child bigger than itself, which may not.
struct Clips {
    /// path -> (scrolls sideways, scrolls down)
    boxes: HashMap<String, (bool, bool)>,
    rects: HashMap<String, [f32; 4]>,
}

impl Clips {
    fn new(els: &[Element], scrolls: &HashSet<String>) -> Clips {
        let mut children: HashMap<&str, Vec<&Element>> = HashMap::new();
        for e in els {
            children.entry(parent(&e.path)).or_default().push(e);
        }
        let mut boxes = HashMap::new();
        for e in els {
            let kids = children
                .get(e.path.as_str())
                .map(Vec::as_slice)
                .unwrap_or(&[]);
            let wide = kids.iter().any(|k| k.rect[2] > e.rect[2] + 1.5);
            let tall = kids.iter().any(|k| k.rect[3] > e.rect[3] + 1.5);
            let last = e.path.rsplit('/').next().unwrap_or("");
            let scroller = scrolls.contains(last) || last == "scroll";
            if scroller || wide || tall {
                let sideways = scroller && wide;
                boxes.insert(e.path.clone(), (sideways, scroller && !sideways));
            }
        }
        let rects = els.iter().map(|e| (e.path.clone(), e.rect)).collect();
        Clips { boxes, rects }
    }

    /// The part of `e` that is drawn: cut by every clipping ancestor, or
    /// only by the scrolling ones along their axis.
    fn shown(&self, e: &Element, scroll_only: bool) -> [f32; 4] {
        let r = e.rect;
        let (mut x0, mut y0, mut x1, mut y1) = (r[0], r[1], r[0] + r[2], r[1] + r[3]);
        for ancestor in ancestors(&e.path) {
            let Some(&(sx, sy)) = self.boxes.get(ancestor) else {
                continue;
            };
            let Some(c) = self.rects.get(ancestor) else {
                continue;
            };
            if sx || !scroll_only {
                x0 = x0.max(c[0]);
                x1 = x1.min(c[0] + c[2]);
            }
            if sy || !scroll_only {
                y0 = y0.max(c[1]);
                y1 = y1.min(c[1] + c[3]);
            }
        }
        [x0, y0, (x1 - x0).max(0.0), (y1 - y0).max(0.0)]
    }

    fn scrolled(&self, path: &str) -> bool {
        ancestors(path).any(|a| self.boxes.get(a).is_some_and(|(sx, sy)| *sx || *sy))
    }
}

fn overlap(a: [f32; 4], b: [f32; 4]) -> (f32, f32) {
    (
        (a[0] + a[2]).min(b[0] + b[2]) - a[0].max(b[0]),
        (a[1] + a[3]).min(b[1] + b[3]) - a[1].max(b[1]),
    )
}

fn check(tree: &Value, known_scrolls: &HashSet<String>) -> Vec<String> {
    let els = elements(tree);
    let viewport = &tree["viewport"];
    let (vw, vh) = (
        viewport[0].as_f64().expect("width") as f32,
        viewport[1].as_f64().expect("height") as f32,
    );
    let mut scrolls = known_scrolls.clone();
    scroll_keys(&tree["accessibility"], &mut scrolls);
    let clips = Clips::new(&els, &scrolls);
    let on_screen = |r: [f32; 4]| r[1] + r[3] > 0.0 && r[1] < vh && r[0] < vw && r[0] + r[2] > 0.0;
    let drawn: Vec<(&Element, [f32; 4])> = els
        .iter()
        .filter(|e| e.visible)
        .map(|e| (e, clips.shown(e, false)))
        .filter(|(_, r)| r[2] > 0.5 && r[3] > 0.5 && on_screen(*r))
        .collect();
    let texts: Vec<&(&Element, [f32; 4])> =
        drawn.iter().filter(|(e, _)| e.text.is_some()).collect();
    let mut out = Vec::new();

    for (i, (a, ra)) in texts.iter().enumerate() {
        for (b, rb) in &texts[i + 1..] {
            if a.path.starts_with(&format!("{}/", b.path))
                || b.path.starts_with(&format!("{}/", a.path))
                || layer(&a.path) != layer(&b.path)
            {
                continue;
            }
            let (x, y) = overlap(*ra, *rb);
            if x > 1.5 && y > 3.0 {
                out.push(format!(
                    "overlap: {:?} and {:?} ({x:.0}x{y:.0})",
                    a.text.as_deref().unwrap_or(""),
                    b.text.as_deref().unwrap_or("")
                ));
            }
        }
    }

    for (e, shown) in &texts {
        let scrolled = clips.shown(e, true);
        if shown[2] < scrolled[2] - 1.5 || shown[3] < scrolled[3] - 1.5 {
            out.push(format!(
                "clipped: {:?} shows {:.0}x{:.0} of {:.0}x{:.0}",
                e.text.as_deref().unwrap_or(""),
                shown[2],
                shown[3],
                scrolled[2],
                scrolled[3]
            ));
        }
    }

    let by_path: HashMap<&str, &Element> = els.iter().map(|e| (e.path.as_str(), e)).collect();
    let mut reported = BTreeSet::new();
    for (e, _) in &drawn {
        let labelled = e.text.is_some()
            || e.key.is_some()
            || matches!(e.role.as_str(), "button" | "badge" | "icon");
        // A grip straddles the rule it drags.
        if !labelled || e.role == "separator" {
            continue;
        }
        let ppath = parent(&e.path);
        let Some(p) = by_path.get(ppath) else {
            continue;
        };
        if p.rect[2] <= 0.5 || clips.boxes.contains_key(ppath) || clips.scrolled(ppath) {
            continue;
        }
        let (r, q) = (e.rect, p.rect);
        for (side, amount) in [
            ("left", q[0] - r[0]),
            ("right", r[0] + r[2] - q[0] - q[2]),
            ("top", q[1] - r[1]),
            ("bottom", r[1] + r[3] - q[1] - q[3]),
        ] {
            if amount > 1.5 && reported.insert((ppath.to_owned(), side)) {
                out.push(format!(
                    "spill: {} sticks {amount:.1}pt out of {} on the {side}",
                    e.text.clone().unwrap_or_else(|| label(e)),
                    label(p)
                ));
            }
        }
    }

    let mut children: HashMap<&str, Vec<&Element>> = HashMap::new();
    for e in &els {
        children.entry(parent(&e.path)).or_default().push(e);
    }
    for (ppath, kids) in &children {
        let Some(p) = by_path.get(ppath) else {
            continue;
        };
        // Tabs stand on their strip's rule by design.
        let tab = p.role == "tab";
        if tab || p.role == "text" || !(16.0..=44.0).contains(&p.rect[3]) {
            continue;
        }
        let lines: Vec<&&Element> = kids
            .iter()
            .filter(|k| k.text.is_some() && k.visible)
            .collect();
        if lines.is_empty() {
            continue;
        }
        let top = lines.iter().map(|k| k.rect[1]).fold(f32::MAX, f32::min);
        let bottom = lines
            .iter()
            .map(|k| k.rect[1] + k.rect[3])
            .fold(f32::MIN, f32::max);
        let height = p.rect[3];
        if bottom - top >= height - 0.5 {
            continue;
        }
        // A wrapping row's lines sit from the top.
        let tops: BTreeSet<i32> = lines.iter().map(|k| k.rect[1].round() as i32).collect();
        if tops.len() > 1 && (tops.last().unwrap() - tops.first().unwrap()) as f32 > height / 3.0 {
            continue;
        }
        // A key stands on the first line of a value that takes several.
        if (top - p.rect[1]).abs() < 0.6 && height >= 2.0 * (bottom - top) - 0.5 {
            continue;
        }
        let dy = (top + bottom) / 2.0 - (p.rect[1] + height / 2.0);
        if dy.abs() > 1.01 {
            out.push(format!(
                "off centre: {:?} sits {dy:+.1}pt from the middle of {}",
                lines[0].text.as_deref().unwrap_or(""),
                label(p)
            ));
        }
    }

    for (e, shown) in &drawn {
        if matches!(layer(&e.path), "shell" | "") || e.key.is_none() {
            continue;
        }
        if shown[0] < -0.5
            || shown[1] < -0.5
            || shown[0] + shown[2] > vw + 0.5
            || shown[1] + shown[3] > vh + 0.5
        {
            out.push(format!(
                "offscreen: {} leaves the {vw}x{vh} window",
                label(e)
            ));
        }
    }
    out
}

#[test]
fn every_scene_keeps_its_layout_at_every_size() {
    if std::env::var_os("PINEST_SKIP_VISUAL").is_some() {
        return;
    }
    let dir = temp_dir();
    let mut runs: Vec<(String, String, Vec<&str>)> = scenes()
        .into_iter()
        .map(|scene| (scene.clone(), scene, Vec::new()))
        .collect();
    for (name, scene, presses) in PRESSES {
        runs.push((name.to_string(), scene.to_string(), presses.to_vec()));
    }
    let mut trees = Vec::new();
    for (name, scene, presses) in &runs {
        for &size in SIZES {
            trees.push((
                format!("{name} at {}x{}", size.0, size.1),
                render(&dir, name, scene, presses, size),
            ));
        }
    }
    // A modal makes the page behind it inert, which drops the page's scroll
    // views from the accessibility tree; the other scenes still name them.
    let mut known = HashSet::new();
    for (_, tree) in &trees {
        scroll_keys(&tree["accessibility"], &mut known);
    }
    let mut failures = Vec::new();
    for (name, tree) in &trees {
        for problem in check(tree, &known) {
            failures.push(format!("{name}: {problem}"));
        }
    }
    let _ = fs::remove_dir_all(&dir);
    assert!(
        failures.is_empty(),
        "layout problems:\n{}",
        failures.join("\n")
    );
}
