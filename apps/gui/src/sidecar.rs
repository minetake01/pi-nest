//! State for the CLIProxyAPI sidecar page: its version and health, and the
//! in-progress subscription login. The node owns the sidecar and its keys; the
//! GUI only sees what these RPC answers contain.

use serde_json::Value;

#[derive(Clone, Debug, Default, PartialEq, Eq)]
pub struct SidecarStatus {
    pub installed: bool,
    pub version: String,
    pub running: bool,
    pub latest: String,
    pub update_available: bool,
}

impl SidecarStatus {
    pub fn parse(value: &Value) -> Result<Self, String> {
        let object = value
            .as_object()
            .ok_or_else(|| "sidecar status is not an object".to_owned())?;
        let text = |key: &str| {
            object
                .get(key)
                .and_then(Value::as_str)
                .unwrap_or_default()
                .to_owned()
        };
        Ok(Self {
            installed: object
                .get("installed")
                .and_then(Value::as_bool)
                .unwrap_or(false),
            version: text("version"),
            running: object
                .get("running")
                .and_then(Value::as_bool)
                .unwrap_or(false),
            latest: text("latest"),
            update_available: object
                .get("update_available")
                .and_then(Value::as_bool)
                .unwrap_or(false),
        })
    }
}

#[derive(Clone, Debug, Default)]
pub struct SidecarUi {
    pub loading: bool,
    pub status: Option<SidecarStatus>,
    pub error: Option<String>,
    pub notice: Option<String>,
    pub oauth_url: Option<String>,
    pub oauth_state: Option<String>,
    pub oauth_message: Option<String>,
    pub oauth_busy: bool,
}

impl SidecarUi {
    pub fn clear_login(&mut self) {
        self.oauth_url = None;
        self.oauth_state = None;
        self.oauth_message = None;
        self.oauth_busy = false;
    }
}

/// Opens an authorization URL in the system browser. The URL only carries the
/// OAuth start parameters; the management key stays in the node.
pub fn open_external(url: &str) -> Result<(), String> {
    #[cfg(target_os = "windows")]
    let spawned = std::process::Command::new("cmd")
        .args(["/c", "start", "", url])
        .spawn();
    #[cfg(target_os = "macos")]
    let spawned = std::process::Command::new("open").arg(url).spawn();
    #[cfg(all(unix, not(target_os = "macos")))]
    let spawned = std::process::Command::new("xdg-open").arg(url).spawn();
    spawned.map(|_| ()).map_err(|error| error.to_string())
}
