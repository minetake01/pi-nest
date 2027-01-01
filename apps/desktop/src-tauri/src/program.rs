//! The `pod-harness-node` program, which runs both the node and the link to the Hub.

use std::fs::File;
use std::path::PathBuf;

use tauri::{AppHandle, Manager};
use tokio::process::Command;

const BINARY: &str = if cfg!(windows) { "pod-harness-node.exe" } else { "pod-harness-node" };

/// An installed app has the program beside it; a development build finds the one
/// built in the repository.
fn find() -> Result<PathBuf, String> {
    if let Ok(value) = std::env::var("POD_HARNESS_NODE_BIN") {
        let path = PathBuf::from(&value);
        if !path.is_file() {
            return Err(format!("POD_HARNESS_NODE_BIN のファイルがありません: {value}"));
        }
        return Ok(path);
    }
    let exe = std::env::current_exe().map_err(|error| error.to_string())?;
    exe.parent()
        .map(|folder| folder.join(BINARY))
        .into_iter()
        .chain(exe.ancestors().map(|folder| folder.join("backend").join("bin").join(BINARY)))
        .find(|candidate| candidate.is_file())
        .ok_or_else(|| format!("{BINARY} が見つかりません。インストールし直してください"))
}

pub fn command() -> Result<Command, String> {
    let mut command = Command::new(find()?);
    command.kill_on_drop(true);
    #[cfg(windows)]
    {
        const CREATE_NO_WINDOW: u32 = 0x0800_0000;
        command.creation_flags(CREATE_NO_WINDOW);
    }
    Ok(command)
}

pub fn cannot_start(error: std::io::Error) -> String {
    format!("{BINARY} を起動できません: {error}")
}

pub fn create_log(app: &AppHandle, name: &str) -> Result<(File, PathBuf), String> {
    let folder = app.path().app_log_dir().map_err(|error| error.to_string())?;
    let path = folder.join(name);
    std::fs::create_dir_all(&folder)
        .and_then(|()| File::create(&path))
        .map(|file| (file, path.clone()))
        .map_err(|error| format!("{} に書き込めません: {error}", path.display()))
}
