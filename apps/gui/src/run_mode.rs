//! Whether this process is a normal desktop app or a verification run.
//!
//! Rune owns the headless flags, but `--scene` and our own `--no-connect` are
//! not part of `is_headless()`. Keeping the policy here makes the guards
//! testable before a window, tray, single-instance pipe or child process exists.

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub struct RunMode {
    pub headless: bool,
    pub verification: bool,
    pub minimized: bool,
    pub no_connect: bool,
    pub no_local_node: bool,
}

impl RunMode {
    pub fn detect() -> Self {
        let args: Vec<String> = std::env::args().skip(1).collect();
        Self::from_args(
            &args,
            rune::tooling::is_headless(),
            env_flag("PI_NEST_NO_CONNECT"),
            env_flag("PI_NEST_NO_LOCAL_NODE"),
        )
    }

    pub fn from_args(
        args: &[String],
        rune_headless: bool,
        no_connect_env: bool,
        no_local_node_env: bool,
    ) -> Self {
        let scene = has_flag(args, "--scene");
        let no_connect = no_connect_env || has_flag(args, "--no-connect");
        let no_local_node = no_local_node_env || has_flag(args, "--no-local-node");
        let headless = rune_headless || has_any_flag(args, HEADLESS_FLAGS);
        let verification = headless || scene || no_connect;
        Self {
            headless,
            verification,
            minimized: has_flag(args, "--minimized"),
            no_connect,
            no_local_node,
        }
    }

    /// A normal launch that has a tray and may keep running after close.
    pub fn desktop(&self) -> bool {
        !self.verification
    }

    pub fn tray(&self) -> bool {
        self.desktop()
    }

    pub fn single_instance(&self) -> bool {
        self.desktop()
    }

    /// `--minimized` only means "windowless" when there is a tray to come back
    /// from. Verification runs deliberately ignore it.
    pub fn start_minimized(&self) -> bool {
        self.desktop() && self.minimized
    }

    /// Only the app a person runs writes their settings file: a render or a
    /// scripted run that picks a session must not change what they open next.
    pub fn persists_settings(&self) -> bool {
        self.desktop()
    }

    pub fn local_node(&self) -> bool {
        self.desktop() && !self.no_local_node
    }
}

const HEADLESS_FLAGS: &[&str] = &[
    "--snap",
    "--tree",
    "--script",
    "--video",
    "--list-scenes",
    "--html",
    "--trace",
    "--strip",
    "--frames",
    "--duration",
    "--first-pixels",
    "--list-windows",
    "--desktop",
    "--playground",
    "--window-script",
];

fn has_flag(args: &[String], name: &str) -> bool {
    args.iter()
        .any(|arg| arg == name || arg.starts_with(&format!("{name}=")))
}

fn has_any_flag(args: &[String], names: &[&str]) -> bool {
    names.iter().any(|name| has_flag(args, name))
}

fn env_flag(name: &str) -> bool {
    std::env::var(name)
        .ok()
        .is_some_and(|value| matches!(value.trim(), "1" | "true" | "TRUE" | "yes"))
}

#[cfg(test)]
mod tests {
    use super::*;

    fn args(values: &[&str]) -> Vec<String> {
        values.iter().map(|value| (*value).to_owned()).collect()
    }

    #[test]
    fn a_plain_launch_is_the_desktop_app() {
        let mode = RunMode::from_args(&[], false, false, false);
        assert!(mode.desktop());
        assert!(mode.tray());
        assert!(mode.single_instance());
        assert!(mode.local_node());
        assert!(!mode.start_minimized());
    }

    #[test]
    fn verification_modes_disable_tray_single_instance_and_local_node() {
        for args in [
            args(&["--snap", "out.png"]),
            args(&["--tree", "out.json"]),
            args(&["--script", "run.json"]),
            args(&["--video", "out.mp4"]),
            args(&["--scene", "conversation"]),
            args(&["--no-connect"]),
        ] {
            let mode = RunMode::from_args(&args, false, false, false);
            assert!(mode.verification, "{args:?}");
            assert!(!mode.tray(), "{args:?}");
            assert!(!mode.single_instance(), "{args:?}");
            assert!(!mode.local_node(), "{args:?}");
            assert!(!mode.persists_settings(), "{args:?}");
            assert!(!mode.start_minimized(), "{args:?}");
        }
    }

    #[test]
    fn no_local_node_only_disables_the_child() {
        let mode = RunMode::from_args(
            &args(&["--no-local-node", "--minimized"]),
            false,
            false,
            false,
        );
        assert!(mode.desktop());
        assert!(mode.tray());
        assert!(!mode.local_node());
        assert!(mode.start_minimized());
    }

    #[test]
    fn env_switches_are_equivalent_to_flags() {
        let mode = RunMode::from_args(&[], false, true, true);
        assert!(mode.verification);
        assert!(!mode.local_node());
    }

    #[test]
    fn minimized_is_ignored_in_verification() {
        let mode = RunMode::from_args(
            &args(&["--scene", "empty", "--minimized"]),
            false,
            false,
            false,
        );
        assert!(mode.verification);
        assert!(!mode.start_minimized());
    }
}
