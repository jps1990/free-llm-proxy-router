use std::fs::{self, OpenOptions};
use std::path::PathBuf;
use std::process::{Child, Command, Stdio};
use std::sync::Mutex;
use tauri::State;

const HOSTNAME: &str = "ia.chatprout.com";

#[derive(Default)]
pub struct CursorTunnel(Mutex<Option<Child>>);

fn profile_dir() -> Result<PathBuf, String> {
    if let Some(path) = std::env::var_os("CURSOR_PROXY_DIR") {
        return Ok(PathBuf::from(path));
    }
    let home = std::env::var_os("HOME").ok_or("Could not find your home folder.")?;
    Ok(PathBuf::from(home).join(".config/free-llm-proxy-router/cursor"))
}

fn script(app: &tauri::AppHandle, name: &str) -> Result<Command, String> {
    let proxy = super::proxy_command(app)?;
    let root = proxy.get_current_dir().ok_or("Could not locate the Cursor scripts.")?;
    let path = root.join("scripts").join(name);
    if !path.is_file() {
        return Err("Could not locate the Cursor scripts.".into());
    }
    let mut command = Command::new("bash");
    command.arg(path).current_dir(root).stdin(Stdio::null());
    command.env("CURSOR_PROXY_BINARY", proxy.get_program());
    command.env("CURSOR_KEYS_BINARY", proxy.get_program());
    let scanner = if root.join("free-llm-scan").is_file() {
        root.join("free-llm-scan")
    } else {
        root.join("bin/free-llm-scan")
    };
    if scanner.is_file() {
        command.env("CURSOR_SCAN_BINARY", scanner);
    }
    if !root.join(".env").exists() {
        command.env("CURSOR_PROVIDER_ENV", super::env_file()?);
    }
    Ok(command)
}

impl CursorTunnel {
    pub fn stop(&self) -> Result<(), String> {
        let mut slot = self.0.lock().map_err(|_| "Router state unavailable.")?;
        if let Some(child) = slot.as_mut() {
            if child.try_wait().map_err(|error| error.to_string())?.is_none() {
                signal_process_group(child.id())?;
                child.wait().map_err(|error| error.to_string())?;
            }
            *slot = None;
        }
        Ok(())
    }
}

#[cfg(unix)]
fn signal_process_group(id: u32) -> Result<(), String> {
    let status = Command::new("kill")
        .args(["-TERM", "--", &format!("-{id}")])
        .status()
        .map_err(|error| error.to_string())?;
    if !status.success() {
        return Err("Could not stop the Cursor tunnel.".into());
    }
    Ok(())
}

#[cfg(not(unix))]
fn signal_process_group(_: u32) -> Result<(), String> {
    Err("The Cursor tunnel launcher requires Linux.".into())
}

#[tauri::command]
pub fn cursor_tunnel(app: tauri::AppHandle, action: String, state: State<'_, CursorTunnel>) -> Result<String, String> {
    if action == "stop" {
        state.stop()?;
        return Ok("stopped".into());
    }
    let mut slot = state.0.lock().map_err(|_| "Router state unavailable.")?;
    if let Some(child) = slot.as_mut() {
        if child.try_wait().map_err(|error| error.to_string())?.is_none() {
            return Ok("running".into());
        }
        if action == "status" {
            return Ok("exited".into());
        }
        *slot = None;
    }
    if action == "status" {
        return Ok("stopped".into());
    }
    if action != "start" || !cfg!(target_os = "linux") {
        return Err("The Cursor tunnel launcher requires Linux.".into());
    }

    let directory = profile_dir()?;
    fs::create_dir_all(&directory).map_err(|error| error.to_string())?;
    let mut options = OpenOptions::new();
    options.create(true).write(true).truncate(true);
    let mut command = script(&app, "cursor-tunnel.sh")?;
    #[cfg(unix)] {
        use std::os::unix::{fs::OpenOptionsExt, process::CommandExt};
        options.mode(0o600);
        command.process_group(0);
    }
    let log = options.open(directory.join("tunnel.log")).map_err(|error| error.to_string())?;
    *slot = Some(command.args(["--existing-route", HOSTNAME])
        .stdout(log.try_clone().map_err(|error| error.to_string())?)
        .stderr(log)
        .spawn().map_err(|error| format!("Could not start the Cursor tunnel: {error}"))?);
    Ok("running".into())
}

#[tauri::command]
pub async fn cursor_tunnel_keys(
    app: tauri::AppHandle, action: String, key_name: Option<String>,
) -> Result<String, String> {
    tauri::async_runtime::spawn_blocking(move || {
        if action == "key-list" && !profile_dir()?.join("access-keys.json").is_file() {
            return Ok("[]".into());
        }
        let mut command = script(&app, "cursor-keys.sh")?;
        match action.as_str() {
            "key-list" => { command.arg("list"); }
            "key" => { command.arg("get-default"); }
            "key-create" | "key-rotate" | "key-revoke" => {
                let name = key_name.ok_or("Enter an API key name.")?;
                command.args([&action[4..], "--", &name]);
            }
            _ => return Err("Unknown key action.".into()),
        }
        let output = command.output().map_err(|error| error.to_string())?;
        if !output.status.success() {
            return Err(String::from_utf8_lossy(&output.stderr).trim().to_owned());
        }
        Ok(String::from_utf8_lossy(&output.stdout).trim().to_owned())
    }).await.map_err(|error| error.to_string())?
}
