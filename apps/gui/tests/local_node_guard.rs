//! Headless verification must not create the local node supervisor.
//!
//! The supervisor writes its log before spawning. A fake node binary plus a
//! temporary log directory therefore give us an observable side effect even
//! when the binary itself is absent.

use std::fs;
use std::path::Path;
use std::process::Command;

#[test]
fn headless_scene_and_no_connect_never_touch_the_local_node_log() {
    let root = Path::new(env!("CARGO_MANIFEST_DIR"));
    let temp = root
        .join("target")
        .join("tmp")
        .join(format!("pinest-gui-guard-{}", std::process::id()));
    let _ = fs::remove_dir_all(&temp);
    fs::create_dir_all(&temp).unwrap();
    let log_dir = temp.join("logs");
    let out = temp.join("guard.json");

    let status = Command::new(env!("CARGO_BIN_EXE_pinest-gui"))
        .args([
            "--tree",
            out.to_str().unwrap(),
            "--scene",
            "empty",
            "--no-connect",
            "--size",
            "1280x820",
            "--scale",
            "1",
            "--theme",
            "dark",
        ])
        .env("RUNE_SYSTEM_FONTS", "off")
        .env("PI_NEST_HUB_URL", "http://127.0.0.1:8080")
        .env("PI_NEST_NODE_TOKEN", "guard-token")
        .env("PI_NEST_NODE_BIN", temp.join("does-not-exist.exe"))
        .env("PI_NEST_REPO_ROOT", root.join("../.."))
        .env("PI_NEST_LOG_DIR", &log_dir)
        .env_remove("PI_NEST_NO_CONNECT")
        .env_remove("PI_NEST_NO_LOCAL_NODE")
        .status()
        .expect("run pinest-gui");
    assert!(status.success());
    assert!(out.is_file());
    assert!(
        !log_dir
            .join(".pi-nest")
            .join("logs")
            .join("pi-node.log")
            .exists(),
        "verification must not start the local node supervisor"
    );
    let _ = fs::remove_dir_all(&temp);
}
