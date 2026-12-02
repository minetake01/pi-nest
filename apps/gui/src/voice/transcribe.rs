//! The local runtime for Whisper, Parakeet and Qwen3-ASR.
//!
//! `transcribe.cpp` is pinned to one release whose native archive carries the
//! shared library and its backends. The app downloads that archive and the
//! GGUF model on demand, then calls the library's C ABI directly: no Python,
//! no child process, and no second copy of the PCM on disk.
//!
//! The ABI is pre-1.0, so both the version and the struct sizes are checked
//! before the first model loads. A mismatch is an error, not a reinterpreted
//! pointer.

use std::ffi::{CStr, CString, c_char, c_void};
use std::fs::{self, File};
use std::path::{Path, PathBuf};
use std::ptr::null_mut;

use super::{LocalModel, Transcript, download, voice_dir};

const VERSION: &str = "0.5.2";

struct RuntimeAsset {
    lane: &'static str,
    url: &'static str,
    sha256: &'static str,
    archive_bytes: u64,
    lib_name: &'static str,
}

impl RuntimeAsset {
    fn root(&self) -> PathBuf {
        voice_dir().join("transcribe").join(VERSION).join(self.lane)
    }

    fn lib_path(&self) -> PathBuf {
        self.root().join(self.lib_name)
    }

    fn archive_path(&self) -> PathBuf {
        voice_dir()
            .join("transcribe")
            .join(VERSION)
            .join(format!("{}.tar.gz", self.lane))
    }
}

fn runtime_asset() -> Result<RuntimeAsset, String> {
    #[cfg(all(target_os = "windows", target_arch = "x86_64"))]
    {
        return Ok(RuntimeAsset {
            lane: "windows-x86_64-cpu-vulkan",
            url: "https://github.com/handy-computer/transcribe.cpp/releases/download/v0.5.2/transcribe-native-0.5.2-windows-x86_64-cpu-vulkan.tar.gz",
            sha256: "1a6e671b2cbf12020772583b14aad0ee0b23b8264cd5fec376fee1112eb028ae",
            archive_bytes: 17_825_819,
            lib_name: "transcribe.dll",
        });
    }
    #[cfg(all(target_os = "macos", target_arch = "aarch64"))]
    {
        return Ok(RuntimeAsset {
            lane: "macos-arm64-metal",
            url: "https://github.com/handy-computer/transcribe.cpp/releases/download/v0.5.2/transcribe-native-0.5.2-macos-arm64-metal.tar.gz",
            sha256: "e61421afccf8fb3d93154e6c84b518b485fb45a06e33038628555d96f8e720f7",
            archive_bytes: 2_619_280,
            lib_name: "libtranscribe.dylib",
        });
    }
    #[cfg(all(target_os = "macos", target_arch = "x86_64"))]
    {
        return Ok(RuntimeAsset {
            lane: "macos-x86_64-cpu",
            url: "https://github.com/handy-computer/transcribe.cpp/releases/download/v0.5.2/transcribe-native-0.5.2-macos-x86_64-cpu.tar.gz",
            sha256: "f2aec2d32908ec471ace9fdebc595752117bdb23421837db9d9334263fb976e2",
            archive_bytes: 1_689_111,
            lib_name: "libtranscribe.dylib",
        });
    }
    #[allow(unreachable_code)]
    Err("この OS 向けのローカル音声ランタイムはありません".to_owned())
}

pub fn runtime_installed() -> bool {
    runtime_asset().is_ok_and(|asset| asset.lib_path().is_file())
}

pub fn runtime_size() -> u64 {
    runtime_asset()
        .map(|asset| asset.archive_bytes)
        .unwrap_or(0)
}

/// Download and unpack the pinned runtime if it is not there yet.
pub fn ensure_runtime(on_progress: &mut dyn FnMut(u64, Option<u64>)) -> Result<(), String> {
    let asset = runtime_asset()?;
    if asset.lib_path().is_file() {
        on_progress(0, None);
        return Ok(());
    }
    let archive = asset.archive_path();
    download::fetch_if_missing(asset.url, &archive, asset.sha256, on_progress)?;
    extract_runtime(&asset, &archive)
}

fn extract_runtime(asset: &RuntimeAsset, archive: &Path) -> Result<(), String> {
    let file = File::open(archive).map_err(|error| format!("{}: {error}", archive.display()))?;
    let decoder = flate2::read::GzDecoder::new(file);
    let mut tar = tar::Archive::new(decoder);
    let temporary = asset.root().with_extension("unpacking");
    if temporary.exists() {
        fs::remove_dir_all(&temporary)
            .map_err(|error| format!("{}: {error}", temporary.display()))?;
    }
    fs::create_dir_all(&temporary).map_err(|error| format!("{}: {error}", temporary.display()))?;
    let entries = tar
        .entries()
        .map_err(|error| format!("アーカイブを読めません: {error}"))?;
    for entry in entries {
        let mut entry = entry.map_err(|error| format!("アーカイブを読めません: {error}"))?;
        entry
            .unpack_in(&temporary)
            .map_err(|error| format!("アーカイブを展開できません: {error}"))?;
    }
    let library = find_file(&temporary, asset.lib_name).ok_or_else(|| {
        format!(
            "アーカイブに {} がありません（{}）",
            asset.lib_name,
            temporary.display()
        )
    })?;
    let directory = library
        .parent()
        .ok_or_else(|| "ランタイムの配置が不正です".to_owned())?;
    let root = asset.root();
    if root.exists() {
        fs::remove_dir_all(&root).map_err(|error| format!("{}: {error}", root.display()))?;
    }
    fs::rename(directory, &root).map_err(|error| {
        format!(
            "{} を {} に移動できません: {error}",
            directory.display(),
            root.display()
        )
    })?;
    let _ = fs::remove_dir_all(&temporary);
    let _ = fs::remove_file(archive);
    Ok(())
}

fn find_file(directory: &Path, name: &str) -> Option<PathBuf> {
    let mut pending = vec![directory.to_path_buf()];
    while let Some(directory) = pending.pop() {
        let entries = fs::read_dir(&directory).ok()?;
        for entry in entries.flatten() {
            let path = entry.path();
            if path.is_dir() {
                pending.push(path);
            } else if path
                .file_name()
                .and_then(|value| value.to_str())
                .is_some_and(|value| value == name)
            {
                return Some(path);
            }
        }
    }
    None
}

pub fn model_path(model: &LocalModel) -> PathBuf {
    voice_dir()
        .join("models")
        .join(model.file.unwrap_or("model.gguf"))
}

pub fn ensure_model(
    model: &LocalModel,
    on_progress: &mut dyn FnMut(u64, Option<u64>),
) -> Result<(), String> {
    let Some(url) = model.url() else {
        return Err(format!("{} の取得先がありません", model.name));
    };
    let Some(sha256) = model.sha256 else {
        return Err(format!("{} の SHA-256 がありません", model.name));
    };
    download::fetch_if_missing(&url, &model_path(model), sha256, on_progress)
}

pub struct LocalEngine {
    lib: &'static TranscribeLib,
    model: *mut c_void,
    session: *mut c_void,
}

impl LocalEngine {
    pub fn load(path: &Path) -> Result<LocalEngine, String> {
        let lib = TranscribeLib::get()?;
        let mut load_params: ModelLoadParams = unsafe { std::mem::zeroed() };
        unsafe { (lib.model_load_params_init)(&mut load_params) };
        let path = CString::new(path.to_string_lossy().as_bytes())
            .map_err(|_| "モデルのパスが不正です".to_owned())?;
        let mut model: *mut c_void = null_mut();
        let status = unsafe { (lib.model_load_file)(path.as_ptr(), &load_params, &mut model) };
        if status != 0 {
            let message = lib.status(status);
            if !model.is_null() {
                unsafe { (lib.model_free)(model) };
            }
            return Err(format!("モデルを読み込めません: {message}"));
        }
        let mut session_params: SessionParams = unsafe { std::mem::zeroed() };
        unsafe { (lib.session_params_init)(&mut session_params) };
        let mut session: *mut c_void = null_mut();
        let status = unsafe { (lib.session_init)(model, &session_params, &mut session) };
        if status != 0 {
            let message = lib.status(status);
            unsafe {
                if !session.is_null() {
                    (lib.session_free)(session);
                }
                if !model.is_null() {
                    (lib.model_free)(model);
                }
            }
            return Err(format!("音声セッションを作れません: {message}"));
        }
        Ok(LocalEngine {
            lib,
            model,
            session,
        })
    }

    pub fn transcribe(
        &mut self,
        samples: &[f32],
        language: Option<&str>,
    ) -> Result<Transcript, String> {
        let mut params: RunParams = unsafe { std::mem::zeroed() };
        unsafe { (self.lib.run_params_init)(&mut params) };
        let language = language
            .map(str::trim)
            .filter(|value| !value.is_empty())
            .map(|value| CString::new(value.as_bytes()))
            .transpose()
            .map_err(|_| "言語コードが不正です".to_owned())?;
        if let Some(language) = &language {
            params.language = language.as_ptr();
        }
        let status = unsafe {
            (self.lib.run)(
                self.session,
                samples.as_ptr(),
                samples.len() as i32,
                &params,
            )
        };
        if status != 0 && status != 18 && status != 19 {
            return Err(format!(
                "文字起こしに失敗しました: {}",
                self.lib.status(status)
            ));
        }
        let pointer = unsafe { (self.lib.full_text)(self.session) };
        if pointer.is_null() {
            return Ok(Transcript {
                text: String::new(),
                truncated: status != 0,
            });
        }
        let text = unsafe { CStr::from_ptr(pointer) }
            .to_string_lossy()
            .into_owned();
        Ok(Transcript {
            text,
            truncated: status == 18 || status == 19,
        })
    }
}

impl Drop for LocalEngine {
    fn drop(&mut self) {
        unsafe {
            if !self.session.is_null() {
                (self.lib.session_free)(self.session);
            }
            if !self.model.is_null() {
                (self.lib.model_free)(self.model);
            }
        }
    }
}

#[repr(C)]
struct ModelLoadParams {
    struct_size: u64,
    backend: i32,
    device: *mut c_void,
    no_mmap: bool,
}

#[repr(C)]
struct SessionParams {
    struct_size: u64,
    n_threads: i32,
    kv_type: i32,
    n_ctx: i32,
}

#[repr(C)]
struct RunParams {
    struct_size: u64,
    task: i32,
    timestamps: i32,
    pnc: i32,
    itn: i32,
    diarize: i32,
    language: *const c_char,
    target_language: *const c_char,
    keep_special_tags: bool,
    family: *const c_void,
    spec_k_drafts: i32,
    vocabulary: *const *const c_char,
    n_vocabulary: i32,
    prompt: *const c_char,
    prefix: *const c_char,
}

type ModelLoadParamsInit = unsafe extern "C" fn(*mut ModelLoadParams);
type ModelLoadFile =
    unsafe extern "C" fn(*const c_char, *const ModelLoadParams, *mut *mut c_void) -> i32;
type ModelFree = unsafe extern "C" fn(*mut c_void);
type SessionParamsInit = unsafe extern "C" fn(*mut SessionParams);
type SessionInit = unsafe extern "C" fn(*mut c_void, *const SessionParams, *mut *mut c_void) -> i32;
type SessionFree = unsafe extern "C" fn(*mut c_void);
type RunParamsInit = unsafe extern "C" fn(*mut RunParams);
type Run = unsafe extern "C" fn(*mut c_void, *const f32, i32, *const RunParams) -> i32;
type FullText = unsafe extern "C" fn(*const c_void) -> *const c_char;
type StatusString = unsafe extern "C" fn(i32) -> *const c_char;
type Version = unsafe extern "C" fn() -> *const c_char;
type AbiStructSize = unsafe extern "C" fn(i32) -> usize;
type InitBackends = unsafe extern "C" fn() -> i32;

struct TranscribeLib {
    model_load_params_init: ModelLoadParamsInit,
    model_load_file: ModelLoadFile,
    model_free: ModelFree,
    session_params_init: SessionParamsInit,
    session_init: SessionInit,
    session_free: SessionFree,
    run_params_init: RunParamsInit,
    run: Run,
    full_text: FullText,
    status_string: StatusString,
}

impl TranscribeLib {
    /// The library is loaded once and never unloaded: the backend modules it
    /// registers outlive any one model, and a second model switch must not
    /// leave them pointing at a freed library.
    fn get() -> Result<&'static TranscribeLib, String> {
        static LIBRARY: std::sync::Mutex<Option<&'static TranscribeLib>> =
            std::sync::Mutex::new(None);
        let mut slot = LIBRARY
            .lock()
            .map_err(|_| "ローカル音声ランタイムの状態を読めません".to_owned())?;
        if let Some(library) = *slot {
            return Ok(library);
        }
        let library: &'static TranscribeLib = Box::leak(Box::new(TranscribeLib::load_inner()?));
        *slot = Some(library);
        Ok(library)
    }

    fn load_inner() -> Result<TranscribeLib, String> {
        let asset = runtime_asset()?;
        let path = asset.lib_path();
        if !path.is_file() {
            return Err("ローカル音声ランタイムがまだ導入されていません".to_owned());
        }
        #[cfg(windows)]
        if let Some(parent) = path.parent() {
            use std::os::windows::ffi::OsStrExt;
            let directory: Vec<u16> = parent
                .as_os_str()
                .encode_wide()
                .chain(std::iter::once(0))
                .collect();
            unsafe {
                windows_sys::Win32::System::LibraryLoader::SetDllDirectoryW(directory.as_ptr());
            }
        }
        let library = unsafe { libloading::Library::new(&path) }
            .map_err(|error| format!("{} を読み込めません: {error}", path.display()))?;
        macro_rules! symbol {
            ($name:literal, $ty:ty) => {{
                let name = concat!($name, "\0");
                *unsafe { library.get::<$ty>(name.as_bytes()) }.map_err(|error| {
                    format!("{} に {} がありません: {error}", path.display(), $name)
                })?
            }};
        }
        let version: Version = symbol!("transcribe_version", Version);
        let abi_size: AbiStructSize = symbol!("transcribe_abi_struct_size", AbiStructSize);
        let init: InitBackends = symbol!("transcribe_init_backends_default", InitBackends);
        let status_string: StatusString = symbol!("transcribe_status_string", StatusString);
        let model_load_params_init: ModelLoadParamsInit =
            symbol!("transcribe_model_load_params_init", ModelLoadParamsInit);
        let model_load_file: ModelLoadFile = symbol!("transcribe_model_load_file", ModelLoadFile);
        let model_free: ModelFree = symbol!("transcribe_model_free", ModelFree);
        let session_params_init: SessionParamsInit =
            symbol!("transcribe_session_params_init", SessionParamsInit);
        let session_init: SessionInit = symbol!("transcribe_session_init", SessionInit);
        let session_free: SessionFree = symbol!("transcribe_session_free", SessionFree);
        let run_params_init: RunParamsInit = symbol!("transcribe_run_params_init", RunParamsInit);
        let run: Run = symbol!("transcribe_run", Run);
        let full_text: FullText = symbol!("transcribe_full_text", FullText);

        let library_version = unsafe { CStr::from_ptr(version()) }
            .to_string_lossy()
            .into_owned();
        if !library_version.starts_with(VERSION) {
            return Err(format!(
                "ローカル音声ランタイムの版が違います（期待 {VERSION}, 実際 {library_version}）"
            ));
        }
        for (which, expected, name) in [
            (0, std::mem::size_of::<ModelLoadParams>(), "ModelLoadParams"),
            (1, std::mem::size_of::<SessionParams>(), "SessionParams"),
            (2, std::mem::size_of::<RunParams>(), "RunParams"),
        ] {
            let actual = unsafe { abi_size(which) };
            if actual != expected {
                return Err(format!(
                    "ローカル音声ランタイムの {name} の大きさが違います（期待 {expected}, 実際 {actual}）"
                ));
            }
        }
        let status = unsafe { init() };
        if status != 0 {
            let pointer = unsafe { status_string(status) };
            let message = if pointer.is_null() {
                format!("status {status}")
            } else {
                unsafe { CStr::from_ptr(pointer) }
                    .to_string_lossy()
                    .into_owned()
            };
            return Err(format!(
                "ローカル音声ランタイムを初期化できません: {message}"
            ));
        }
        // The module stays loaded for the process: backend registrations and
        // the loaded model's code point into it, and a model switch must not
        // pull the floor out from under a backend.
        let _: &'static libloading::Library = Box::leak(Box::new(library));
        Ok(TranscribeLib {
            model_load_params_init,
            model_load_file,
            model_free,
            session_params_init,
            session_init,
            session_free,
            run_params_init,
            run,
            full_text,
            status_string,
        })
    }

    fn status(&self, status: i32) -> String {
        let pointer = unsafe { (self.status_string)(status) };
        if pointer.is_null() {
            return format!("status {status}");
        }
        unsafe { CStr::from_ptr(pointer) }
            .to_string_lossy()
            .into_owned()
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn the_run_params_match_the_pinned_c_abi() {
        assert_eq!(std::mem::size_of::<ModelLoadParams>(), 32);
        assert_eq!(std::mem::size_of::<SessionParams>(), 24);
        assert_eq!(std::mem::size_of::<RunParams>(), 104);
    }

    #[cfg(all(target_os = "windows", target_arch = "x86_64"))]
    #[test]
    fn the_pinned_windows_runtime_is_the_one_the_release_publishes() {
        let asset = runtime_asset().expect("windows asset");
        assert_eq!(asset.lane, "windows-x86_64-cpu-vulkan");
        assert_eq!(asset.lib_name, "transcribe.dll");
    }
}
