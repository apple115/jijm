#![cfg(windows)]

use crate::d3d_pipeline::is_process_elevated;
use crate::proto::{AppInfo, WindowInfo};
use anyhow::{bail, Result};
use std::collections::HashSet;
use std::mem::size_of;
use std::path::{Path, PathBuf};
use windows::core::{PCWSTR, PWSTR};
use windows::Win32::Foundation::{CloseHandle, BOOL, HANDLE, HWND, LPARAM, RECT};
use windows::Win32::Graphics::Dwm::{DwmGetWindowAttribute, DWMWA_CLOAKED};
use windows::Win32::Security::{
    DuplicateTokenEx, SecurityImpersonation, TokenPrimary, TOKEN_ADJUST_DEFAULT,
    TOKEN_ADJUST_SESSIONID, TOKEN_ASSIGN_PRIMARY, TOKEN_DUPLICATE, TOKEN_QUERY,
};
use windows::Win32::System::Threading::{
    CreateProcessWithTokenW, OpenProcess, OpenProcessToken, QueryFullProcessImageNameW,
    LOGON_WITH_PROFILE, PROCESS_CREATION_FLAGS, PROCESS_INFORMATION, PROCESS_NAME_WIN32,
    PROCESS_QUERY_LIMITED_INFORMATION, STARTUPINFOW,
};
use windows::Win32::UI::Shell::ShellExecuteW;
use windows::Win32::UI::WindowsAndMessaging::{
    EnumWindows, GetForegroundWindow, GetShellWindow, GetWindowLongW, GetWindowRect,
    GetWindowTextLengthW, GetWindowTextW, GetWindowThreadProcessId, IsIconic, IsWindowVisible,
    GWL_EXSTYLE, SW_SHOWNORMAL, WS_EX_TOOLWINDOW,
};

fn hwnd_to_id(hwnd: HWND) -> u32 {
    hwnd.0 as usize as u32
}

fn process_image_path(pid: u32) -> Option<String> {
    unsafe {
        let handle = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, pid).ok()?;
        let mut buf = vec![0u16; 1024];
        let mut len = buf.len() as u32;
        let ok = QueryFullProcessImageNameW(
            handle,
            PROCESS_NAME_WIN32,
            PWSTR(buf.as_mut_ptr()),
            &mut len,
        )
        .is_ok();
        let _ = CloseHandle(handle);
        if !ok || len == 0 {
            return None;
        }
        Some(String::from_utf16_lossy(&buf[..len as usize]))
    }
}

fn owner_name_from_path(path: &str) -> String {
    Path::new(path)
        .file_stem()
        .and_then(|s| s.to_str())
        .unwrap_or("App")
        .to_string()
}

fn window_info(hwnd: HWND) -> Option<WindowInfo> {
    unsafe {
        if !IsWindowVisible(hwnd).as_bool() || IsIconic(hwnd).as_bool() {
            return None;
        }
        let ex_style = GetWindowLongW(hwnd, GWL_EXSTYLE) as u32;
        if (ex_style & WS_EX_TOOLWINDOW.0) != 0 {
            return None;
        }
        let mut cloaked: u32 = 0;
        let _ = DwmGetWindowAttribute(
            hwnd,
            DWMWA_CLOAKED,
            (&mut cloaked as *mut u32).cast(),
            size_of::<u32>() as u32,
        );
        if cloaked != 0 {
            return None;
        }
        let mut rect = RECT::default();
        if GetWindowRect(hwnd, &mut rect).is_err() {
            return None;
        }
        // Match macOS minimum window filter (160x90).
        if rect.right - rect.left < 160 || rect.bottom - rect.top < 90 {
            return None;
        }
        let title_len = GetWindowTextLengthW(hwnd);
        if title_len <= 0 {
            return None;
        }
        let mut title_buf = vec![0u16; (title_len + 1) as usize];
        let written = GetWindowTextW(hwnd, &mut title_buf);
        if written <= 0 {
            return None;
        }
        let title = String::from_utf16_lossy(&title_buf[..written as usize]);
        let mut pid = 0u32;
        GetWindowThreadProcessId(hwnd, Some(&mut pid));
        let owner = process_image_path(pid)
            .map(|p| owner_name_from_path(&p))
            .unwrap_or_else(|| "Windows".to_string());
        Some(WindowInfo {
            id: hwnd_to_id(hwnd),
            title,
            owner,
            preview: None,
        })
    }
}

pub fn list_windows() -> Vec<WindowInfo> {
    unsafe extern "system" fn enum_proc(hwnd: HWND, lparam: LPARAM) -> BOOL {
        let out = &mut *(lparam.0 as *mut Vec<WindowInfo>);
        if let Some(info) = window_info(hwnd) {
            out.push(info);
        }
        BOOL(1)
    }
    let mut windows = Vec::new();
    unsafe {
        let _ = EnumWindows(
            Some(enum_proc),
            LPARAM((&mut windows as *mut Vec<WindowInfo>) as isize),
        );
    }
    windows
}

pub fn frontmost_window() -> Option<WindowInfo> {
    let hwnd = unsafe { GetForegroundWindow() };
    if hwnd.0.is_null() {
        return None;
    }
    window_info(hwnd)
}

fn collect_start_menu_shortcuts(dir: &Path, depth: u32, out: &mut Vec<(String, String)>) {
    if depth > 3 {
        return;
    }
    let Ok(entries) = std::fs::read_dir(dir) else {
        return;
    };
    for entry in entries.flatten() {
        let path = entry.path();
        if path.is_dir() {
            collect_start_menu_shortcuts(&path, depth + 1, out);
            continue;
        }
        if path
            .extension()
            .and_then(|e| e.to_str())
            .map(|e| e.eq_ignore_ascii_case("lnk"))
            .unwrap_or(false)
        {
            if let (Some(full), Some(stem)) = (path.to_str(), path.file_stem().and_then(|s| s.to_str())) {
                let lower = stem.to_ascii_lowercase();
                if lower.contains("uninstall") || lower.contains("readme") || lower.contains("help") {
                    continue;
                }
                out.push((full.to_string(), stem.to_string()));
            }
        }
    }
}

pub fn list_apps() -> Vec<AppInfo> {
    unsafe extern "system" fn enum_proc(hwnd: HWND, lparam: LPARAM) -> BOOL {
        let out = &mut *(lparam.0 as *mut Vec<(String, String)>);
        if !IsWindowVisible(hwnd).as_bool() {
            return BOOL(1);
        }
        let mut pid = 0u32;
        GetWindowThreadProcessId(hwnd, Some(&mut pid));
        if let Some(path) = process_image_path(pid) {
            let name = owner_name_from_path(&path);
            out.push((path, name));
        }
        BOOL(1)
    }
    let mut raw: Vec<(String, String)> = Vec::new();
    unsafe {
        let _ = EnumWindows(
            Some(enum_proc),
            LPARAM((&mut raw as *mut Vec<(String, String)>) as isize),
        );
    }
    let mut seen_paths = HashSet::new();
    let mut seen_names = HashSet::new();
    let mut apps = Vec::new();
    for (path, name) in raw {
        if seen_paths.insert(path.to_ascii_lowercase()) {
            seen_names.insert(name.to_ascii_lowercase());
            apps.push(AppInfo {
                bundle_id: path,
                name,
                icon: None,
                running: true,
            });
        }
    }

    // Also include installed Start Menu shortcuts (not currently running).
    let mut shortcut_dirs: Vec<PathBuf> = Vec::new();
    if let Ok(appdata) = std::env::var("APPDATA") {
        shortcut_dirs.push(PathBuf::from(appdata).join(r"Microsoft\Windows\Start Menu\Programs"));
    }
    if let Ok(progdata) = std::env::var("PROGRAMDATA") {
        shortcut_dirs.push(PathBuf::from(progdata).join(r"Microsoft\Windows\Start Menu\Programs"));
    }
    let mut shortcuts = Vec::new();
    for dir in shortcut_dirs {
        collect_start_menu_shortcuts(&dir, 0, &mut shortcuts);
    }
    shortcuts.sort_by(|a, b| a.1.to_ascii_lowercase().cmp(&b.1.to_ascii_lowercase()));
    for (path, name) in shortcuts {
        if apps.len() >= 120 {
            break;
        }
        if seen_names.insert(name.to_ascii_lowercase()) {
            apps.push(AppInfo {
                bundle_id: path,
                name,
                icon: None,
                running: false,
            });
        }
    }
    apps
}

/// Launches an application de-elevated to medium integrity by duplicating the
/// desktop shell (`explorer.exe`) primary token so user GUI apps never inherit
/// jijm-host's Task Scheduler admin elevation. Never silently falls back to an
/// elevated `ShellExecuteW` when elevated.
pub fn open_app_deelevated(target: &str) -> Result<()> {
    let target = target.trim();
    if target.is_empty() {
        bail!("empty bundle_id");
    }
    if is_process_elevated() {
        return launch_via_shell_token(target);
    }
    let wide_target: Vec<u16> = target.encode_utf16().chain(Some(0)).collect();
    let wide_open: Vec<u16> = "open".encode_utf16().chain(Some(0)).collect();
    let rc = unsafe {
        ShellExecuteW(
            HWND::default(),
            PCWSTR(wide_open.as_ptr()),
            PCWSTR(wide_target.as_ptr()),
            PCWSTR::null(),
            PCWSTR::null(),
            SW_SHOWNORMAL,
        )
    };
    if (rc.0 as isize) <= 32 {
        bail!("ShellExecuteW failed with code {}", rc.0 as isize);
    }
    Ok(())
}

fn launch_via_shell_token(target: &str) -> Result<()> {
    unsafe {
        let shell_hwnd = GetShellWindow();
        if shell_hwnd.0.is_null() {
            bail!("no desktop shell window available for de-elevation");
        }
        let mut shell_pid = 0u32;
        GetWindowThreadProcessId(shell_hwnd, Some(&mut shell_pid));
        if shell_pid == 0 {
            bail!("no desktop shell pid");
        }
        let shell_proc = OpenProcess(PROCESS_QUERY_LIMITED_INFORMATION, false, shell_pid)?;
        let mut shell_tok = HANDLE::default();
        let tok_res = OpenProcessToken(shell_proc, TOKEN_DUPLICATE | TOKEN_QUERY, &mut shell_tok);
        let _ = CloseHandle(shell_proc);
        tok_res?;

        let mut primary_tok = HANDLE::default();
        let dup_res = DuplicateTokenEx(
            shell_tok,
            TOKEN_QUERY
                | TOKEN_DUPLICATE
                | TOKEN_ASSIGN_PRIMARY
                | TOKEN_ADJUST_DEFAULT
                | TOKEN_ADJUST_SESSIONID,
            None,
            SecurityImpersonation,
            TokenPrimary,
            &mut primary_tok,
        );
        let _ = CloseHandle(shell_tok);
        dup_res?;

        // Direct .exe runs directly; .lnk shortcuts / URIs launch via unelevated cmd.exe /c start.
        let lower = target.to_ascii_lowercase();
        let cmd_str = if lower.ends_with(".exe") {
            format!("\"{}\"", target)
        } else {
            format!("cmd.exe /c start \"\" \"{}\"", target.replace('"', ""))
        };
        let mut cmdline: Vec<u16> = cmd_str.encode_utf16().chain(Some(0)).collect();
        let si = STARTUPINFOW {
            cb: size_of::<STARTUPINFOW>() as u32,
            ..Default::default()
        };
        let mut pi = PROCESS_INFORMATION::default();
        let launch_res = CreateProcessWithTokenW(
            primary_tok,
            LOGON_WITH_PROFILE,
            PCWSTR::null(),
            PWSTR(cmdline.as_mut_ptr()),
            PROCESS_CREATION_FLAGS(0),
            None,
            PCWSTR::null(),
            &si,
            &mut pi,
        );
        let _ = CloseHandle(primary_tok);
        launch_res?;
        let _ = CloseHandle(pi.hThread);
        let _ = CloseHandle(pi.hProcess);
        Ok(())
    }
}
