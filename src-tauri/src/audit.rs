use serde::{Deserialize, Serialize};
use std::collections::{HashMap, HashSet};
use std::fs::{self, OpenOptions};
use std::io::{BufRead, BufReader};
use std::net::TcpStream;
use std::path::{Path, PathBuf};
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, Instant};
use tauri::State;
use tauri_plugin_opener::OpenerExt;

#[derive(Default)]
pub struct AuditRouter(Mutex<Option<Child>>);

#[derive(Clone, Default, Serialize)]
pub struct AuditScanStatus {
    pub running: bool,
    pub current_role: String,
    pub batch: u32,
    pub total_batches: u32,
    pub completed_roles: Vec<String>,
    pub skipped_roles: Vec<String>,
    pub run_dir: String,
    pub report_path: String,
    pub error: String,
    pub logs: Vec<String>,
}

pub struct AuditScan {
    child: Arc<Mutex<Option<Child>>>,
    status: Arc<Mutex<AuditScanStatus>>,
    stopped: Arc<AtomicBool>,
}

impl Default for AuditScan {
    fn default() -> Self {
        Self {
            child: Arc::new(Mutex::new(None)),
            status: Arc::new(Mutex::new(AuditScanStatus::default())),
            stopped: Arc::new(AtomicBool::new(false)),
        }
    }
}

#[derive(Serialize)]
pub struct RepoEntry {
    pub name: String,
    pub path: String,
    pub kind: String,
}

#[derive(Deserialize)]
struct ProgressEvent {
    #[serde(rename = "type", default)]
    ev_type: String,
    #[serde(default)]
    role: String,
    #[serde(default)]
    batch: u32,
    #[serde(default)]
    total_batches: u32,
    #[serde(default)]
    message: String,
    #[serde(default)]
    run_dir: String,
    #[serde(default)]
    report_path: String,
}

fn terminate_gracefully(child: &mut Child, grace: Duration) {
    #[cfg(unix)]
    {
        let _ = Command::new("kill")
            .args(["-TERM", &child.id().to_string()])
            .status();
        let deadline = Instant::now() + grace;
        while Instant::now() < deadline {
            if matches!(child.try_wait(), Ok(Some(_))) {
                return;
            }
            thread::sleep(Duration::from_millis(50));
        }
    }
    let _ = child.kill();
    let _ = child.wait();
}

impl AuditRouter {
    pub fn stop(&self) -> Result<(), String> {
        let mut slot = self.0.lock().map_err(|_| "Audit router state unavailable.")?;
        if let Some(mut child) = slot.take() {
            terminate_gracefully(&mut child, Duration::from_millis(600));
        }
        Ok(())
    }
}

impl AuditScan {
    pub fn stop(&self) -> Result<(), String> {
        self.stopped.store(true, Ordering::SeqCst);
        let mut slot = self.child.lock().map_err(|_| "Audit scan state unavailable.")?;
        if let Some(mut child) = slot.take() {
            terminate_gracefully(&mut child, Duration::from_millis(800));
        }
        if let Ok(mut st) = self.status.lock() {
            st.running = false;
        }
        Ok(())
    }
}

fn audit_reports_dir() -> Result<PathBuf, String> {
    let dir = super::data_dir()?.join("audit-reports");
    fs::create_dir_all(&dir).map_err(|e| format!("Could not create audit reports folder: {e}"))?;
    Ok(dir)
}

fn validate_report_path(reports_root: &Path, raw_path: &str) -> Result<PathBuf, String> {
    let trimmed = raw_path.trim();
    if trimmed.is_empty() {
        return Err("Report path cannot be empty.".into());
    }
    let canon_root = reports_root
        .canonicalize()
        .map_err(|e| format!("Audit reports folder unavailable: {e}"))?;
    let canon_target = Path::new(trimmed)
        .canonicalize()
        .map_err(|e| format!("Report path does not exist: {e}"))?;
    if !canon_target.starts_with(&canon_root) {
        return Err("Only files inside the local audit-reports directory can be opened.".into());
    }
    Ok(canon_target)
}

fn detect_repo_kind(dir: &Path) -> &'static str {
    for marker in ["app.json", "app.config.js", "app.config.ts", "eas.json"] {
        if dir.join(marker).is_file() {
            return "expo";
        }
    }
    let pkg = dir.join("package.json");
    if pkg.is_file() {
        if let Ok(content) = fs::read_to_string(&pkg) {
            if content.contains("\"expo\"") {
                return "expo";
            }
        }
        return "webapp";
    }
    "other"
}

fn is_candidate_repo(dir: &Path) -> bool {
    dir.join(".git").exists()
        || dir.join("package.json").is_file()
        || dir.join("app.json").is_file()
        || dir.join("go.mod").is_file()
        || dir.join("Cargo.toml").is_file()
}

#[tauri::command]
pub fn audit_list_repos(base_dir: Option<String>) -> Result<Vec<RepoEntry>, String> {
    let home = std::env::var_os("HOME")
        .or_else(|| std::env::var_os("USERPROFILE"))
        .map(PathBuf::from)
        .ok_or_else(|| "Could not find your home folder.".to_string())?;

    let roots: Vec<PathBuf> = match base_dir.filter(|s| !s.trim().is_empty()) {
        Some(custom) => vec![PathBuf::from(custom)],
        None => vec![home.join("Documents").join("GitHub"), home.join("github")],
    };

    let mut seen = HashSet::new();
    let mut repos = Vec::new();
    for root in roots {
        let Ok(entries) = fs::read_dir(&root) else {
            continue;
        };
        for entry in entries.flatten() {
            let path = entry.path();
            if !path.is_dir() || !is_candidate_repo(&path) {
                continue;
            }
            let canon = path.canonicalize().unwrap_or_else(|_| path.clone());
            if !seen.insert(canon.clone()) {
                continue;
            }
            let name = path
                .file_name()
                .map(|n| n.to_string_lossy().to_string())
                .unwrap_or_else(|| canon.display().to_string());
            repos.push(RepoEntry {
                name,
                path: path.to_string_lossy().to_string(),
                kind: detect_repo_kind(&path).to_string(),
            });
        }
    }

    repos.sort_by(|a, b| {
        let rank = |k: &str| match k {
            "expo" => 0,
            "webapp" => 1,
            _ => 2,
        };
        rank(&a.kind)
            .cmp(&rank(&b.kind))
            .then_with(|| a.name.to_lowercase().cmp(&b.name.to_lowercase()))
    });
    Ok(repos)
}

#[tauri::command]
pub async fn audit_router(
    app: tauri::AppHandle,
    action: String,
    port: Option<u16>,
    ollama_url: Option<String>,
    state: State<'_, AuditRouter>,
) -> Result<String, String> {
    let port = port.unwrap_or(8090);
    if port == 0 {
        return Err("Choose a port between 1 and 65535.".into());
    }

    match action.as_str() {
        "stop" => {
            state.stop()?;
        }
        "start" => {
            let data = super::data_dir()?;
            fs::create_dir_all(&data).map_err(|e| format!("Could not create config folder: {e}"))?;
            let log_path = data.join("audit-router.log");

            let mut slot = state.0.lock().map_err(|_| "Audit router state unavailable.")?;
            let alive = match slot.as_mut() {
                Some(child) => match child.try_wait() {
                    Ok(None) => true,
                    _ => {
                        *slot = None;
                        false
                    }
                },
                None => false,
            };
            if !alive {
                let log_file = OpenOptions::new()
                    .create(true)
                    .write(true)
                    .truncate(true)
                    .open(&log_path)
                    .map_err(|e| format!("Could not open audit router log: {e}"))?;
                let stderr_file = log_file
                    .try_clone()
                    .map_err(|e| format!("Could not clone audit router log handle: {e}"))?;

                let mut cmd = super::proxy_command(&app)?;
                cmd.args(["audit", "start", "--port", &port.to_string()])
                    .stdin(Stdio::null())
                    .stdout(Stdio::from(log_file))
                    .stderr(Stdio::from(stderr_file));
                let child = cmd
                    .spawn()
                    .map_err(|e| format!("Could not start the audit router: {e}"))?;
                *slot = Some(child);
            }

            // Poll up to 2s for either TCP readiness or immediate startup failure.
            let deadline = Instant::now() + Duration::from_secs(2);
            while Instant::now() < deadline {
                if let Some(child) = slot.as_mut() {
                    if let Ok(Some(exit)) = child.try_wait() {
                        *slot = None;
                        let detail = fs::read_to_string(&log_path).unwrap_or_default();
                        let last = detail.lines().rev().find(|l| !l.trim().is_empty()).unwrap_or("");
                        return Err(if last.is_empty() {
                            format!("Audit router exited immediately ({exit}).")
                        } else {
                            format!("Audit router failed to start: {last}")
                        });
                    }
                }
                if TcpStream::connect(("127.0.0.1", port)).is_ok() {
                    break;
                }
                thread::sleep(Duration::from_millis(100));
            }
        }
        "status" => {
            let mut slot = state.0.lock().map_err(|_| "Audit router state unavailable.")?;
            if let Some(child) = slot.as_mut() {
                if matches!(child.try_wait(), Ok(Some(_))) {
                    *slot = None;
                }
            }
        }
        _ => return Err("Unknown audit router action.".into()),
    }

    let ollama = ollama_url
        .filter(|s| !s.trim().is_empty())
        .unwrap_or_else(|| "http://127.0.0.1:11434".to_string());

    tauri::async_runtime::spawn_blocking(move || {
        let mut cmd = super::proxy_command(&app)?;
        cmd.args([
            "audit",
            "status",
            "--port",
            &port.to_string(),
            "--ollama",
            &ollama,
            "--json",
        ])
        .stdin(Stdio::null());
        let output = cmd
            .output()
            .map_err(|e| format!("Could not query audit status: {e}"))?;
        if !output.status.success() {
            return Err(String::from_utf8_lossy(&output.stderr).trim().to_string());
        }
        Ok(String::from_utf8_lossy(&output.stdout).trim().to_string())
    })
    .await
    .map_err(|e| e.to_string())?
}

#[allow(clippy::too_many_arguments)]
#[tauri::command]
pub fn audit_scan(
    app: tauri::AppHandle,
    action: String,
    root: Option<String>,
    proxy_url: Option<String>,
    ollama_url: Option<String>,
    skip_ollama: Option<bool>,
    local_url: Option<String>,
    roles: Option<Vec<String>>,
    model_overrides: Option<HashMap<String, String>>,
    passive_checks: Option<bool>,
    skip_heavy: Option<bool>,
    max_files: Option<u32>,
    state: State<'_, AuditScan>,
) -> Result<AuditScanStatus, String> {
    match action.as_str() {
        "status" => {
            let st = state
                .status
                .lock()
                .map_err(|_| "Audit scan state unavailable.")?;
            return Ok(st.clone());
        }
        "stop" => {
            state.stop()?;
            let st = state
                .status
                .lock()
                .map_err(|_| "Audit scan state unavailable.")?;
            return Ok(st.clone());
        }
        "start" => {}
        _ => return Err("Unknown audit scan action.".into()),
    }

    let target_root = root
        .map(|s| s.trim().to_string())
        .filter(|s| !s.is_empty())
        .ok_or_else(|| "Choose a repository folder to scan.".to_string())?;
    if !Path::new(&target_root).is_dir() {
        return Err(format!("Repository folder does not exist: {target_root}"));
    }

    let mut child_slot = state
        .child
        .lock()
        .map_err(|_| "Audit scan state unavailable.")?;
    if let Some(child) = child_slot.as_mut() {
        if matches!(child.try_wait(), Ok(None)) {
            return Err("An audit scan is already running.".into());
        }
        *child_slot = None;
    }

    state.stopped.store(false, Ordering::SeqCst);

    let out_dir = audit_reports_dir()?;
    let mut cmd = super::proxy_command(&app)?;
    cmd.args([
        "audit",
        "scan",
        "--root",
        &target_root,
        "--out",
        &out_dir.to_string_lossy(),
        "--json-progress",
    ]);

    if let Some(p) = proxy_url.filter(|s| !s.trim().is_empty()) {
        cmd.args(["--proxy", p.trim()]);
    }
    if let Some(o) = ollama_url.filter(|s| !s.trim().is_empty()) {
        cmd.args(["--ollama", o.trim()]);
    }
    if skip_ollama.unwrap_or(false) {
        cmd.arg("--skip-ollama");
    }
    if let Some(lu) = local_url.filter(|s| !s.trim().is_empty()) {
        cmd.args(["--local-url", lu.trim()]);
    }
    if !passive_checks.unwrap_or(true) {
        cmd.arg("--no-passive-checks");
    }
    if skip_heavy.unwrap_or(false) {
        cmd.arg("--skip-heavy");
    }
    if let Some(mf) = max_files.filter(|&n| n > 0) {
        cmd.args(["--max-files", &mf.to_string()]);
    }
    if let Some(rlist) = roles.filter(|v| !v.is_empty()) {
        cmd.args(["--roles", &rlist.join(",")]);
    }
    if let Some(overrides) = model_overrides {
        for (role, model) in overrides {
            let r = role.trim();
            let m = model.trim();
            if !r.is_empty() && !m.is_empty() {
                cmd.args(["--model-override", &format!("{r}={m}")]);
            }
        }
    }

    let mut child = cmd
        .stdin(Stdio::null())
        .stdout(Stdio::piped())
        .stderr(Stdio::piped())
        .spawn()
        .map_err(|e| format!("Could not start audit scan: {e}"))?;

    let stdout = child.stdout.take();
    let stderr = child.stderr.take();

    let fresh = AuditScanStatus {
        running: true,
        logs: vec![format!("Scan started on {target_root}")],
        ..AuditScanStatus::default()
    };
    {
        let mut st = state
            .status
            .lock()
            .map_err(|_| "Audit scan state unavailable.")?;
        *st = fresh.clone();
    }
    *child_slot = Some(child);
    drop(child_slot);

    let status_ref = Arc::clone(&state.status);
    let child_ref = Arc::clone(&state.child);
    let stopped_ref = Arc::clone(&state.stopped);

    let err_lines = Arc::new(Mutex::new(Vec::<String>::new()));
    let stderr_handle = stderr.map(|se| {
        let err_buf = Arc::clone(&err_lines);
        thread::spawn(move || {
            for line in BufReader::new(se).lines().map_while(Result::ok) {
                let t = line.trim().to_string();
                if !t.is_empty() {
                    if let Ok(mut v) = err_buf.lock() {
                        v.push(t);
                        if v.len() > 20 {
                            let excess = v.len() - 20;
                            v.drain(0..excess);
                        }
                    }
                }
            }
        })
    });

    thread::spawn(move || {
        if let Some(so) = stdout {
            for line in BufReader::new(so).lines().map_while(Result::ok) {
                apply_progress_line(&status_ref, &line);
            }
        }
        if let Some(h) = stderr_handle {
            let _ = h.join();
        }
        let exit_ok = {
            if let Ok(mut slot) = child_ref.lock() {
                if let Some(mut c) = slot.take() {
                    c.wait().map(|s| s.success()).unwrap_or(false)
                } else {
                    false
                }
            } else {
                false
            }
        };
        let was_stopped = stopped_ref.load(Ordering::SeqCst);
        if let Ok(mut st) = status_ref.lock() {
            st.running = false;
            if !was_stopped && !exit_ok && st.error.is_empty() {
                if let Ok(errs) = err_lines.lock() {
                    if let Some(err_line) = errs
                        .iter()
                        .find(|l| l.starts_with("Error:"))
                        .or_else(|| errs.first())
                    {
                        st.error = err_line.trim_start_matches("Error:").trim().to_string();
                    }
                }
            }
        }
    });

    Ok(fresh)
}

#[tauri::command]
pub fn open_local_path(app: tauri::AppHandle, path: String) -> Result<(), String> {
    let root = audit_reports_dir()?;
    let safe_path = validate_report_path(&root, &path)?;
    app.opener()
        .open_path(safe_path.to_string_lossy().to_string(), None::<&str>)
        .map_err(|e| format!("Could not open report: {e}"))
}

fn apply_progress_line(status_ref: &Arc<Mutex<AuditScanStatus>>, line: &str) {
    let Ok(ev) = serde_json::from_str::<ProgressEvent>(line) else {
        return;
    };
    let Ok(mut st) = status_ref.lock() else {
        return;
    };
    if !ev.run_dir.is_empty() {
        st.run_dir = ev.run_dir;
    }
    if !ev.report_path.is_empty() {
        st.report_path = ev.report_path;
    }
    match ev.ev_type.as_str() {
        "role_start" => {
            st.current_role = ev.role.clone();
            st.batch = 1;
            st.total_batches = 1;
        }
        "batch_start" => {
            st.current_role = ev.role.clone();
            st.batch = if ev.batch > 0 { ev.batch } else { 1 };
            st.total_batches = if ev.total_batches > 0 { ev.total_batches } else { 1 };
        }
        "role_done" => {
            if !ev.role.is_empty() && !st.completed_roles.contains(&ev.role) {
                st.completed_roles.push(ev.role.clone());
            }
        }
        "role_skipped" => {
            if !ev.role.is_empty() && !st.skipped_roles.contains(&ev.role) {
                st.skipped_roles.push(ev.role.clone());
            }
        }
        "error" => {
            st.error = ev.message.clone();
        }
        "done" => {
            st.current_role.clear();
            st.running = false;
        }
        _ => {}
    }
    if !ev.message.is_empty() {
        let entry = if ev.role.is_empty() {
            ev.message
        } else {
            format!("[{}] {}", ev.role, ev.message)
        };
        st.logs.push(entry);
        if st.logs.len() > 60 {
            let excess = st.logs.len() - 60;
            st.logs.drain(0..excess);
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::time::UNIX_EPOCH;

    fn temp_dir(prefix: &str) -> PathBuf {
        let nanos = std::time::SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap()
            .as_nanos();
        let dir = std::env::temp_dir().join(format!("{prefix}-{nanos}"));
        fs::create_dir_all(&dir).unwrap();
        dir
    }

    #[test]
    fn test_open_local_path_rejects_escape_and_symlink() {
        let base = temp_dir("audit-path-test");
        let reports = base.join("audit-reports");
        fs::create_dir_all(&reports).unwrap();
        let valid = reports.join("report.md");
        fs::write(&valid, "# ok").unwrap();

        let outside = base.join("outside.txt");
        fs::write(&outside, "secret").unwrap();

        assert!(validate_report_path(&reports, &valid.to_string_lossy()).is_ok());

        let traversal = format!("{}/../outside.txt", reports.display());
        assert!(validate_report_path(&reports, &traversal).is_err());

        #[cfg(unix)]
        {
            let link = reports.join("escape.md");
            std::os::unix::fs::symlink(&outside, &link).unwrap();
            assert!(validate_report_path(&reports, &link.to_string_lossy()).is_err());
        }

        let _ = fs::remove_dir_all(&base);
    }

    #[test]
    fn test_detect_repo_kind_identifies_expo_and_webapp() {
        let base = temp_dir("audit-repo-kind");
        let expo = base.join("my-expo");
        let web = base.join("my-web");
        let other = base.join("my-go");
        fs::create_dir_all(&expo).unwrap();
        fs::create_dir_all(&web).unwrap();
        fs::create_dir_all(&other).unwrap();

        fs::write(expo.join("app.json"), "{}").unwrap();
        fs::write(expo.join("package.json"), "{}").unwrap();
        fs::write(web.join("package.json"), r#"{"name":"web"}"#).unwrap();
        fs::write(other.join("go.mod"), "module x").unwrap();

        assert_eq!(detect_repo_kind(&expo), "expo");
        assert_eq!(detect_repo_kind(&web), "webapp");
        assert_eq!(detect_repo_kind(&other), "other");

        let _ = fs::remove_dir_all(&base);
    }

    #[test]
    fn test_progress_parsing_preserves_utf8_and_ignores_embedded_keys() {
        let status = Arc::new(Mutex::new(AuditScanStatus::default()));
        let line = r#"{"type":"batch_start","role":"sast","batch":2,"total_batches":3,"message":"Revue statique — lot 2/3 (Exécution avec \"role\":\"fake\")","run_dir":"/tmp/étoile"}"#;
        apply_progress_line(&status, line);
        let st = status.lock().unwrap();
        assert_eq!(st.current_role, "sast");
        assert_eq!(st.batch, 2);
        assert_eq!(st.total_batches, 3);
        assert_eq!(st.run_dir, "/tmp/étoile");
        assert!(
            st.logs[0].contains("Revue statique — lot 2/3 (Exécution"),
            "UTF-8 corrupted in log: {:?}",
            st.logs
        );
    }
}
