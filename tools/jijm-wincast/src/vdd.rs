#![cfg(windows)]

//! Virtual display (VDD) handling for screen casting.
//!
//! Windows has no user-mode API to create a monitor; a signed IddCx driver
//! (e.g. the open-source VirtualDrivers/MttVDD) must be installed first.
//! This module therefore only *uses* an already-installed VDD:
//!
//! 1. Fast path: if the requested size is already in the driver's mode
//!    list, switch to it directly with `ChangeDisplaySettingsExW`.
//! 2. MttVDD custom-size path: the MttVDD driver only enumerates the
//!    resolutions listed in `C:\VirtualDisplayDriver\vdd_settings.xml`.
//!    For an arbitrary (e.g. phone-sized) resolution we insert the new
//!    mode into that file (preserving every other setting) and restart
//!    the `Root\MttVDD` device node so the driver re-reads it, then apply
//!    the mode. This mirrors TailRemote's integration. When the process
//!    is not elevated we fall back to the driver's own `RELOAD_DRIVER`
//!    named-pipe command.
//!
//! Other IddCx drivers (IddSampleDriver, Parsec VDD, ...) keep the
//! direct path only; their mode lists are not ours to rewrite.

use crate::keymap::ScreenRect;
use crate::proto::VirtualDisplaySpec;
use anyhow::{bail, Result};
use std::collections::HashMap;
use std::mem::size_of;
use std::path::Path;
use std::sync::Mutex;
use std::time::{Duration, Instant};
use windows::core::PCWSTR;
use windows::Win32::Devices::DeviceAndDriverInstallation::{
    CM_Disable_DevNode, CM_Enable_DevNode, CM_Get_DevNode_Status, SetupDiCallClassInstaller,
    SetupDiDestroyDeviceInfoList, SetupDiEnumDeviceInfo, SetupDiGetClassDevsW,
    SetupDiGetDeviceRegistryPropertyW, SetupDiSetClassInstallParamsW, CM_DISABLE_UI_NOT_OK,
    CM_PROB_DISABLED, CM_PROB_DISABLED_SERVICE, CR_SUCCESS, DICS_ENABLE, DICS_FLAG_GLOBAL,
    DIF_PROPERTYCHANGE, DIGCF_PRESENT, DN_HAS_PROBLEM, GUID_DEVCLASS_DISPLAY, SPDRP_HARDWAREID,
    SP_CLASSINSTALL_HEADER, SP_DEVINFO_DATA, SP_PROPCHANGE_PARAMS,
};
use windows::Win32::Devices::Display::{SetDisplayConfig, SDC_APPLY, SDC_TOPOLOGY_EXTEND};
use windows::Win32::Foundation::{CloseHandle, GENERIC_READ, GENERIC_WRITE, HANDLE, HWND};
use windows::Win32::Graphics::Gdi::{
    ChangeDisplaySettingsExW, EnumDisplayDevicesW, EnumDisplaySettingsW, CDS_TEST,
    CDS_UPDATEREGISTRY, DEVMODEW, DISPLAY_DEVICEW, DISPLAY_DEVICE_ACTIVE, DISP_CHANGE_SUCCESSFUL,
    DM_BITSPERPEL, DM_DISPLAYFREQUENCY, DM_PELSHEIGHT, DM_PELSWIDTH, ENUM_CURRENT_SETTINGS,
    ENUM_DISPLAY_SETTINGS_MODE,
};
use windows::Win32::Storage::FileSystem::{
    CreateFileW, WriteFile, FILE_FLAGS_AND_ATTRIBUTES, FILE_SHARE_MODE, OPEN_EXISTING,
};
use windows::Win32::System::Pipes::{
    SetNamedPipeHandleState, WaitNamedPipeW, PIPE_READMODE_MESSAGE,
};

const KNOWN_VDD_SIGNATURES: &[&str] = &[
    "virtual display driver",
    "iddsampledriver",
    "parsec virtual display",
    "mttvdd",
    "sudomaker",
    "indirect display",
];

const MTT_SETTINGS_DIR: &str = r"C:\VirtualDisplayDriver";
const MTT_SETTINGS_FILE: &str = r"C:\VirtualDisplayDriver\vdd_settings.xml";
const MTT_PIPE_NAME: &str = r"\\.\pipe\MTTVirtualDisplayPipe";
/// After a driver reload the virtual output can take a couple of seconds
/// to re-enumerate, attach and accept the new mode.
const RELOAD_WAIT: Duration = Duration::from_secs(10);

#[derive(Debug, Clone)]
pub struct VddInfo {
    pub device_name: String,
    pub display_id: u32,
    /// True for the VirtualDrivers/MttVDD family, whose mode list is
    /// driven by `vdd_settings.xml` and can be extended at runtime.
    pub is_mtt: bool,
}

static SAVED_MODES: std::sync::OnceLock<Mutex<HashMap<u32, (String, DEVMODEW)>>> =
    std::sync::OnceLock::new();

fn saved_modes() -> &'static Mutex<HashMap<u32, (String, DEVMODEW)>> {
    SAVED_MODES.get_or_init(|| Mutex::new(HashMap::new()))
}

fn wide_to_string(buf: &[u16]) -> String {
    let end = buf.iter().position(|&c| c == 0).unwrap_or(buf.len());
    String::from_utf16_lossy(&buf[..end])
}

fn base_devmode() -> DEVMODEW {
    DEVMODEW {
        dmSize: size_of::<DEVMODEW>() as u16,
        ..Default::default()
    }
}

/// Enumerates display devices as `(display_id, device_name, device_string,
/// device_id)`. `display_id` is the 1-based enumeration index.
/// With `active_only`, only `DISPLAY_DEVICE_ACTIVE` devices are returned.
pub fn list_displays(active_only: bool) -> Vec<(u32, String, String, String)> {
    let mut out = Vec::new();
    let mut dev_idx: u32 = 0;
    loop {
        let mut dd = DISPLAY_DEVICEW {
            cb: size_of::<DISPLAY_DEVICEW>() as u32,
            ..Default::default()
        };
        let ok = unsafe { EnumDisplayDevicesW(PCWSTR::null(), dev_idx, &mut dd, 0).as_bool() };
        if !ok {
            break;
        }
        dev_idx += 1;
        if active_only && (dd.StateFlags & DISPLAY_DEVICE_ACTIVE) == 0 {
            continue;
        }
        out.push((
            dev_idx,
            wide_to_string(&dd.DeviceName),
            wide_to_string(&dd.DeviceString),
            wide_to_string(&dd.DeviceID),
        ));
    }
    out
}

/// Returns active Windows display device names paired with their 1-based display ID.
pub fn list_active_displays() -> Vec<(u32, String, String, String)> {
    list_displays(true)
}

pub fn display_device_name_for_id(display_id: u32) -> Option<String> {
    if display_id == 0 {
        return None;
    }
    list_active_displays()
        .into_iter()
        .find(|(id, _, _, _)| *id == display_id)
        .map(|(_, name, _, _)| name)
}

pub fn monitor_rect_for_display_id(display_id: u32) -> Option<ScreenRect> {
    let dev_name = display_device_name_for_id(display_id)?;
    let cur = current_mode(&dev_name)?;
    if cur.dmPelsWidth == 0 || cur.dmPelsHeight == 0 {
        return None;
    }
    let pos = unsafe { cur.Anonymous1.Anonymous2.dmPosition };
    Some(ScreenRect {
        left: pos.x,
        top: pos.y,
        width: cur.dmPelsWidth as i32,
        height: cur.dmPelsHeight as i32,
    })
}

fn is_mtt_device(device_string: &str, device_id: &str) -> bool {
    let ds = device_string.to_ascii_lowercase();
    let di = device_id.to_ascii_lowercase();
    ds.contains("mttvdd") || di.contains("mttvdd") || ds.contains("virtual display driver")
}

/// Scans active Windows display adapters for a known open-source IddCx VDD.
pub fn detect_vdd() -> Option<VddInfo> {
    for (id, dev_name, dev_string, dev_id) in list_active_displays() {
        let ds = dev_string.to_ascii_lowercase();
        let di = dev_id.to_ascii_lowercase();
        if KNOWN_VDD_SIGNATURES
            .iter()
            .any(|sig| ds.contains(sig) || di.contains(sig))
        {
            return Some(VddInfo {
                device_name: dev_name,
                display_id: id,
                is_mtt: is_mtt_device(&dev_string, &dev_id),
            });
        }
    }
    None
}

/// Finds an MttVDD display device even when it is not currently attached
/// to the desktop (can happen right after a driver reload).
fn find_mtt_device_name(active_only: bool) -> Option<String> {
    list_displays(active_only)
        .into_iter()
        .find(|(_, _, s, d)| is_mtt_device(s, d))
        .map(|(_, name, _, _)| name)
}

fn current_mode(device_name: &str) -> Option<DEVMODEW> {
    let wide_name: Vec<u16> = device_name.encode_utf16().chain(Some(0)).collect();
    let mut dm = base_devmode();
    let ok = unsafe {
        EnumDisplaySettingsW(PCWSTR(wide_name.as_ptr()), ENUM_CURRENT_SETTINGS, &mut dm).as_bool()
    };
    if ok {
        Some(dm)
    } else {
        None
    }
}

fn remember_original(vdd: &VddInfo, current: DEVMODEW) {
    if let Ok(mut guard) = saved_modes().lock() {
        guard
            .entry(vdd.display_id)
            .or_insert((vdd.device_name.clone(), current));
    }
}

fn sanitize_refresh(freq: u32) -> u32 {
    if (30..=240).contains(&freq) {
        freq
    } else {
        60
    }
}
fn mode_enumerated(device_name: &str, target_w: u32, target_h: u32) -> bool {
    let wide_name: Vec<u16> = device_name.encode_utf16().chain(Some(0)).collect();
    let mut idx: u32 = 0;
    loop {
        let mut m = base_devmode();
        let ok = unsafe {
            EnumDisplaySettingsW(
                PCWSTR(wide_name.as_ptr()),
                ENUM_DISPLAY_SETTINGS_MODE(idx),
                &mut m,
            )
            .as_bool()
        };
        if !ok {
            return false;
        }
        if m.dmPelsWidth == target_w && m.dmPelsHeight == target_h {
            return true;
        }
        idx += 1;
    }
}

/// Switches `device_name` to `target_w`x`target_h`. Prefers an exactly
/// enumerated mode (32bpp, refresh closest to the current one); falls
/// back to synthesising a DEVMODE from the current mode for drivers
/// that do not enumerate usable modes.
fn apply_mode(device_name: &str, current: &DEVMODEW, target_w: u32, target_h: u32) -> Result<()> {
    let wide_name: Vec<u16> = device_name.encode_utf16().chain(Some(0)).collect();
    let wide = PCWSTR(wide_name.as_ptr());
    let preferred = sanitize_refresh(current.dmDisplayFrequency);

    let mut best: Option<DEVMODEW> = None;
    let mut best_key: Option<(bool, i64, u32)> = None;
    let mut idx: u32 = 0;
    loop {
        let mut m = base_devmode();
        let ok = unsafe {
            EnumDisplaySettingsW(wide, ENUM_DISPLAY_SETTINGS_MODE(idx), &mut m).as_bool()
        };
        if !ok {
            break;
        }
        idx += 1;
        if m.dmPelsWidth == target_w && m.dmPelsHeight == target_h {
            let diff = (m.dmDisplayFrequency as i64 - preferred as i64).abs();
            // Prefer 32bpp, then refresh closest to preferred, then higher Hz.
            let key = (m.dmBitsPerPel != 32, diff, u32::MAX - m.dmDisplayFrequency);
            if best_key.map_or(true, |bk| key < bk) {
                best_key = Some(key);
                best = Some(m);
            }
        }
    }

    if let Some(mut mode) = best {
        mode.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT | DM_DISPLAYFREQUENCY | DM_BITSPERPEL;
        if unsafe { ChangeDisplaySettingsExW(wide, Some(&mode), None, CDS_TEST, None) }
            == DISP_CHANGE_SUCCESSFUL
        {
            let res = unsafe {
                ChangeDisplaySettingsExW(wide, Some(&mode), None, CDS_UPDATEREGISTRY, None)
            };
            if res == DISP_CHANGE_SUCCESSFUL {
                return Ok(());
            }
            bail!("ChangeDisplaySettingsExW failed with code {}", res.0);
        }
        // Enumerated mode failed the test; fall through to synthesis.
    }

    let mut next = *current;
    next.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT;
    next.dmPelsWidth = target_w;
    next.dmPelsHeight = target_h;
    let res =
        unsafe { ChangeDisplaySettingsExW(wide, Some(&next), None, CDS_UPDATEREGISTRY, None) };
    if res != DISP_CHANGE_SUCCESSFUL {
        bail!("ChangeDisplaySettingsExW failed with code {}", res.0);
    }
    Ok(())
}

pub fn set_virtual_display(spec: &VirtualDisplaySpec) -> Result<u32> {
    let vdd =
        detect_vdd().ok_or_else(|| anyhow::anyhow!("no IddCx virtual display driver found"))?;
    let scale = if spec.scale == 0 {
        1
    } else {
        spec.scale.min(2)
    };
    let target_w = (spec.width * scale).clamp(640, 4096);
    let target_h = (spec.height * scale).clamp(480, 4096);
    let current = current_mode(&vdd.device_name).ok_or_else(|| {
        anyhow::anyhow!(
            "failed to query current display mode for {}",
            vdd.device_name
        )
    })?;

    if current.dmPelsWidth == target_w && current.dmPelsHeight == target_h {
        remember_original(&vdd, current);
        return Ok(vdd.display_id);
    }

    // Fast path: the size is already part of the driver's mode list.
    if apply_mode(&vdd.device_name, &current, target_w, target_h).is_ok() {
        remember_original(&vdd, current);
        return Ok(vdd.display_id);
    }

    if !vdd.is_mtt {
        bail!(
            "virtual display does not support {}x{} (ChangeDisplaySettingsExW failed)",
            target_w,
            target_h
        );
    }

    // MttVDD enumerates only the modes in vdd_settings.xml: make sure the
    // target size is listed there, reload the driver if the list or the
    // enumerated modes changed, then apply again.
    let refresh = sanitize_refresh(current.dmDisplayFrequency);
    let outcome = ensure_mtt_resolution(target_w, target_h, refresh)?;
    let needs_reload =
        outcome == EnsureOutcome::Added || !mode_enumerated(&vdd.device_name, target_w, target_h);
    if !needs_reload {
        bail!(
            "virtual display mode {}x{} is listed but switching to it failed",
            target_w,
            target_h
        );
    }
    let _ = reload_mtt_driver();
    let (new_vdd, original) = match wait_and_apply_after_reload(target_w, target_h) {
        Ok(v) => v,
        Err(e) => {
            // Best effort: one more full disable/enable cycle so a failed
            // re-enable above cannot leave the virtual display disabled.
            let _ = reload_mtt_driver();
            return Err(e);
        }
    };
    remember_original(&new_vdd, original);
    Ok(new_vdd.display_id)
}

pub fn restore_virtual_display(display_id: u32) {
    let entry = saved_modes()
        .lock()
        .ok()
        .and_then(|mut g| g.remove(&display_id));
    if let Some((device_name, original)) = entry {
        let wide_name: Vec<u16> = device_name.encode_utf16().chain(Some(0)).collect();
        unsafe {
            let _ = ChangeDisplaySettingsExW(
                PCWSTR(wide_name.as_ptr()),
                Some(&original),
                None,
                CDS_UPDATEREGISTRY,
                None,
            );
        }
    }
}
#[derive(Debug, Clone, Copy, PartialEq, Eq)]
enum EnsureOutcome {
    /// The resolution was already listed in vdd_settings.xml.
    Listed,
    /// The resolution was inserted into vdd_settings.xml.
    Added,
}

/// Parses the `(width, height)` pairs listed in the `<resolutions>`
/// section of an MttVDD settings document.
fn xml_resolutions(xml: &str) -> Vec<(u32, u32)> {
    let segment = match (xml.find("<resolutions>"), xml.find("</resolutions>")) {
        (Some(s), Some(e)) if s < e => &xml[s..e],
        _ => xml,
    };
    let mut out = Vec::new();
    let mut rest = segment;
    while let Some(ws) = rest.find("<width>") {
        let after_w = &rest[ws + "<width>".len()..];
        let Some(we) = after_w.find("</width>") else {
            break;
        };
        let Ok(w) = after_w[..we].trim().parse::<u32>() else {
            rest = &after_w[we..];
            continue;
        };
        let after_val = &after_w[we + "</width>".len()..];
        let Some(hs) = after_val.find("<height>") else {
            break;
        };
        let after_h = &after_val[hs + "<height>".len()..];
        let Some(he) = after_h.find("</height>") else {
            break;
        };
        if let Ok(h) = after_h[..he].trim().parse::<u32>() {
            out.push((w, h));
        }
        rest = &after_h[he..];
    }
    out
}

fn xml_resolution_listed(xml: &str, w: u32, h: u32) -> bool {
    xml_resolutions(xml).contains(&(w, h))
}

/// Returns `xml` with the resolution inserted into `<resolutions>`.
/// Every other setting is preserved verbatim. Returns `None` when the
/// document has no `<resolutions>` section to insert into.
fn xml_with_resolution(xml: &str, w: u32, h: u32, refresh_hz: u32) -> Option<String> {
    if xml_resolution_listed(xml, w, h) {
        return Some(xml.to_owned());
    }
    let idx = xml.find("</resolutions>")?;
    let entry = format!(
        "    <resolution><width>{}</width><height>{}</height><refresh_rate>{}</refresh_rate></resolution>\n  ",
        w, h, refresh_hz
    );
    let mut out = String::with_capacity(xml.len() + entry.len());
    out.push_str(&xml[..idx]);
    out.push_str(&entry);
    out.push_str(&xml[idx..]);
    Some(out)
}

fn default_mtt_settings_xml(w: u32, h: u32, refresh_hz: u32) -> String {
    let mut resolutions = format!(
        "    <resolution><width>{}</width><height>{}</height><refresh_rate>{}</refresh_rate></resolution>\n",
        w, h, refresh_hz
    );
    for (dw, dh) in [
        (1280, 720),
        (1600, 900),
        (1920, 1080),
        (1920, 1200),
        (2560, 1440),
        (2560, 1600),
        (3000, 2000),
        (3440, 1440),
        (3840, 2160),
    ] {
        if (dw, dh) != (w, h) {
            resolutions.push_str(&format!(
                "    <resolution><width>{}</width><height>{}</height><refresh_rate>60</refresh_rate></resolution>\n",
                dw, dh
            ));
        }
    }
    format!(
        "<?xml version='1.0' encoding='utf-8'?>\n<vdd_settings>\n  <monitors>\n    <count>1</count>\n  </monitors>\n  <gpu>\n    <friendlyname>default</friendlyname>\n  </gpu>\n  <global>\n    <g_refresh_rate>60</g_refresh_rate>\n    <g_refresh_rate>90</g_refresh_rate>\n    <g_refresh_rate>120</g_refresh_rate>\n  </global>\n  <resolutions>\n{}  </resolutions>\n  <logging>\n    <SendLogsThroughPipe>true</SendLogsThroughPipe>\n    <logging>false</logging>\n    <debuglogging>false</debuglogging>\n  </logging>\n  <colour>\n    <SDR10bit>false</SDR10bit>\n    <HDRPlus>false</HDRPlus>\n    <ColourFormat>RGB</ColourFormat>\n  </colour>\n  <cursor>\n    <HardwareCursor>true</HardwareCursor>\n    <CursorMaxX>128</CursorMaxX>\n    <CursorMaxY>128</CursorMaxY>\n    <AlphaCursorSupport>true</AlphaCursorSupport>\n  </cursor>\n  <iddcx>\n    <D3D12SwapChain>true</D3D12SwapChain>\n    <VirtualI2c>false</VirtualI2c>\n    <StaticDesktopReencodeFrameCount>0</StaticDesktopReencodeFrameCount>\n  </iddcx>\n</vdd_settings>\n",
        resolutions
    )
}

fn write_text_atomic(path: &Path, content: &str) -> std::io::Result<()> {
    let tmp = path.with_extension("xml.tmp-jijm");
    std::fs::write(&tmp, content)?;
    match std::fs::rename(&tmp, path) {
        Ok(()) => Ok(()),
        Err(e) => {
            let _ = std::fs::remove_file(&tmp);
            Err(e)
        }
    }
}

/// Makes sure `w`x`h` is listed in MttVDD's `vdd_settings.xml`, inserting
/// it (and only it) when missing. The file belongs to the driver install
/// under `C:\VirtualDisplayDriver`; we refuse to follow a symlink there.
fn ensure_mtt_resolution(w: u32, h: u32, refresh_hz: u32) -> Result<EnsureOutcome> {
    let path = Path::new(MTT_SETTINGS_FILE);
    if let Ok(md) = std::fs::symlink_metadata(path) {
        if md.file_type().is_symlink() {
            bail!(
                "{} is a symlink; refusing to rewrite MttVDD settings",
                MTT_SETTINGS_FILE
            );
        }
    }
    match std::fs::read_to_string(path) {
        Ok(xml) => {
            if xml_resolution_listed(&xml, w, h) {
                return Ok(EnsureOutcome::Listed);
            }
            let updated = xml_with_resolution(&xml, w, h, refresh_hz).ok_or_else(|| {
                anyhow::anyhow!("{} has no <resolutions> section", MTT_SETTINGS_FILE)
            })?;
            write_text_atomic(path, &updated)
                .map_err(|e| anyhow::anyhow!("failed to update {}: {}", MTT_SETTINGS_FILE, e))?;
            Ok(EnsureOutcome::Added)
        }
        Err(e) if e.kind() == std::io::ErrorKind::NotFound => {
            std::fs::create_dir_all(MTT_SETTINGS_DIR)
                .map_err(|e| anyhow::anyhow!("failed to create {}: {}", MTT_SETTINGS_DIR, e))?;
            let xml = default_mtt_settings_xml(w, h, refresh_hz);
            write_text_atomic(path, &xml)
                .map_err(|e| anyhow::anyhow!("failed to write {}: {}", MTT_SETTINGS_FILE, e))?;
            Ok(EnsureOutcome::Added)
        }
        Err(e) => bail!("failed to read {}: {}", MTT_SETTINGS_FILE, e),
    }
}
/// Sends a wide-string command to the MttVDD user-mode pipe. The driver
/// answers with `RELOAD_DRIVER` by re-reading `vdd_settings.xml`; used as
/// the non-elevated fallback for restarting the device node. We only
/// require the write to land — the response is not read, so a silent
/// driver can never block us here.
fn send_mtt_pipe_command(command: &str) -> bool {
    let pipe_w: Vec<u16> = MTT_PIPE_NAME
        .encode_utf16()
        .chain(std::iter::once(0))
        .collect();
    let cmd_w: Vec<u16> = command.encode_utf16().chain(std::iter::once(0)).collect();
    let cmd_bytes: &[u8] = unsafe {
        std::slice::from_raw_parts(cmd_w.as_ptr() as *const u8, cmd_w.len() * size_of::<u16>())
    };
    for _ in 0..3 {
        let ready = unsafe { WaitNamedPipeW(PCWSTR(pipe_w.as_ptr()), 1500).as_bool() };
        if !ready {
            std::thread::sleep(Duration::from_millis(200));
            continue;
        }
        let handle = unsafe {
            CreateFileW(
                PCWSTR(pipe_w.as_ptr()),
                GENERIC_READ.0 | GENERIC_WRITE.0,
                FILE_SHARE_MODE(0),
                None,
                OPEN_EXISTING,
                FILE_FLAGS_AND_ATTRIBUTES(0),
                HANDLE::default(),
            )
        };
        let Ok(handle) = handle else {
            std::thread::sleep(Duration::from_millis(200));
            continue;
        };
        let _ =
            unsafe { SetNamedPipeHandleState(handle, Some(&PIPE_READMODE_MESSAGE), None, None) };
        let written = unsafe { WriteFile(handle, Some(cmd_bytes), None, None) }.is_ok();
        let _ = unsafe { CloseHandle(handle) };
        if written {
            return true;
        }
        std::thread::sleep(Duration::from_millis(200));
    }
    false
}

fn devnode_enabled(devinst: u32) -> bool {
    let mut status =
        windows::Win32::Devices::DeviceAndDriverInstallation::CM_DEVNODE_STATUS_FLAGS(0);
    let mut problem = windows::Win32::Devices::DeviceAndDriverInstallation::CM_PROB(0);
    let cr = unsafe { CM_Get_DevNode_Status(&mut status, &mut problem, devinst, 0) };
    if cr != CR_SUCCESS {
        return false;
    }
    let has_problem = (status.0 & DN_HAS_PROBLEM.0) != 0;
    !(has_problem && (problem == CM_PROB_DISABLED || problem == CM_PROB_DISABLED_SERVICE))
}

fn enable_devnode(
    devices: windows::Win32::Devices::DeviceAndDriverInstallation::HDEVINFO,
    data: &SP_DEVINFO_DATA,
) -> bool {
    for _ in 0..5 {
        if unsafe { CM_Enable_DevNode(data.DevInst, 0) } == CR_SUCCESS
            && devnode_enabled(data.DevInst)
        {
            return true;
        }
        std::thread::sleep(Duration::from_millis(250));
    }
    // SetupAPI property-change fallback (same device, class-installer path).
    let mut params = SP_PROPCHANGE_PARAMS::default();
    params.ClassInstallHeader.cbSize = size_of::<SP_CLASSINSTALL_HEADER>() as u32;
    params.ClassInstallHeader.InstallFunction = DIF_PROPERTYCHANGE;
    params.StateChange = DICS_ENABLE;
    params.Scope = DICS_FLAG_GLOBAL;
    params.HwProfile = 0;
    let set = unsafe {
        SetupDiSetClassInstallParamsW(
            devices,
            Some(data),
            Some(&params.ClassInstallHeader),
            size_of::<SP_PROPCHANGE_PARAMS>() as u32,
        )
    };
    if set.is_ok()
        && unsafe { SetupDiCallClassInstaller(DIF_PROPERTYCHANGE, devices, Some(data)) }.is_ok()
    {
        std::thread::sleep(Duration::from_millis(200));
        return devnode_enabled(data.DevInst);
    }
    false
}

/// Splits a REG_MULTI_SZ byte buffer into lower-cased strings.
fn wide_multisz_lower(bytes: &[u8]) -> Vec<String> {
    let words: Vec<u16> = bytes
        .chunks_exact(2)
        .map(|c| u16::from_le_bytes([c[0], c[1]]))
        .collect();
    words
        .split(|&c| c == 0)
        .map(|part| String::from_utf16_lossy(part).to_lowercase())
        .filter(|s| !s.is_empty())
        .collect()
}

/// Restarts the `Root\MttVDD` device node via SetupAPI so the driver
/// re-reads `vdd_settings.xml`. Requires elevation; returns false when
/// the node cannot be found or cycled (the caller then falls back to
/// the pipe command and still tries to apply the mode).
fn reload_mtt_driver_via_setupapi() -> bool {
    let devices = match unsafe {
        SetupDiGetClassDevsW(
            Some(&GUID_DEVCLASS_DISPLAY),
            PCWSTR::null(),
            HWND::default(),
            DIGCF_PRESENT,
        )
    } {
        Ok(d) => d,
        Err(_) => return false,
    };
    let mut result = false;
    let mut data = SP_DEVINFO_DATA::default();
    data.cbSize = size_of::<SP_DEVINFO_DATA>() as u32;
    let mut idx: u32 = 0;
    loop {
        let enumerated = unsafe { SetupDiEnumDeviceInfo(devices, idx, &mut data) };
        if enumerated.is_err() {
            break;
        }
        idx += 1;
        let mut buf = vec![0u8; 1024];
        let got = unsafe {
            SetupDiGetDeviceRegistryPropertyW(
                devices,
                &data,
                SPDRP_HARDWAREID,
                None,
                Some(&mut buf),
                None,
            )
        };
        if got.is_err() {
            continue;
        }
        let ids = wide_multisz_lower(&buf);
        if !ids
            .iter()
            .any(|id| id == r"root\mttvdd" || id.contains("mttvdd"))
        {
            continue;
        }
        if unsafe { CM_Disable_DevNode(data.DevInst, CM_DISABLE_UI_NOT_OK) } == CR_SUCCESS {
            std::thread::sleep(Duration::from_millis(250));
            result = enable_devnode(devices, &data);
        }
        break;
    }
    let _ = unsafe { SetupDiDestroyDeviceInfoList(devices) };
    result
}

fn reload_mtt_driver() -> bool {
    if crate::d3d_pipeline::is_process_elevated() && reload_mtt_driver_via_setupapi() {
        return true;
    }
    send_mtt_pipe_command("RELOAD_DRIVER")
}
fn extend_topology() {
    let _ = unsafe { SetDisplayConfig(None, None, SDC_TOPOLOGY_EXTEND | SDC_APPLY) };
}

/// A freshly reloaded virtual output sometimes comes back cloned onto a
/// physical display (same position); mode changes are then meaningless
/// until the topology is extended.
fn is_cloned_display(device_name: &str, cur: &DEVMODEW) -> bool {
    let pos = unsafe { cur.Anonymous1.Anonymous2.dmPosition };
    for (_, name, _, _) in list_active_displays() {
        if name == device_name {
            continue;
        }
        if let Some(other) = current_mode(&name) {
            let opos = unsafe { other.Anonymous1.Anonymous2.dmPosition };
            if opos.x == pos.x && opos.y == pos.y {
                return true;
            }
        }
    }
    false
}

/// Polls until the (possibly reloaded) virtual display is attached and
/// accepts the target mode. Returns the display info and the mode that
/// was current just before applying, for later restoration.
fn wait_and_apply_after_reload(target_w: u32, target_h: u32) -> Result<(VddInfo, DEVMODEW)> {
    let start = Instant::now();
    let mut extend_attempted = false;
    let mut last_attach: Option<Instant> = None;
    loop {
        if let Some(vdd) = detect_vdd() {
            if let Some(cur) = current_mode(&vdd.device_name) {
                if !extend_attempted && is_cloned_display(&vdd.device_name, &cur) {
                    extend_topology();
                    extend_attempted = true;
                } else if apply_mode(&vdd.device_name, &cur, target_w, target_h).is_ok() {
                    if let Some(now) = current_mode(&vdd.device_name) {
                        if now.dmPelsWidth == target_w && now.dmPelsHeight == target_h {
                            return Ok((vdd, cur));
                        }
                    }
                }
            }
        } else if find_mtt_device_name(false).is_some() {
            // Present but detached: ask Windows to extend onto it.
            let due = last_attach.map_or(true, |t| t.elapsed() >= Duration::from_secs(2));
            if due {
                extend_topology();
                last_attach = Some(Instant::now());
            }
        }
        if start.elapsed() >= RELOAD_WAIT {
            bail!(
                "virtual display did not come up at {}x{} within {:?} after reload",
                target_w,
                target_h,
                RELOAD_WAIT
            );
        }
        std::thread::sleep(Duration::from_millis(250));
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    const SAMPLE: &str = "<vdd_settings>\n  <monitors><count>2</count></monitors>\n  <resolutions>\n    <resolution><width>1920</width><height>1080</height><refresh_rate>60</refresh_rate></resolution>\n  </resolutions>\n  <colour>RGB</colour>\n</vdd_settings>\n";

    #[test]
    fn xml_lists_existing_resolution() {
        assert!(xml_resolution_listed(SAMPLE, 1920, 1080));
        assert!(!xml_resolution_listed(SAMPLE, 1080, 1920));
        assert!(!xml_resolution_listed(SAMPLE, 1179, 2556));
    }

    #[test]
    fn xml_inserts_new_resolution_preserving_other_settings() {
        let out = xml_with_resolution(SAMPLE, 1179, 2556, 60).unwrap();
        assert!(xml_resolution_listed(&out, 1179, 2556));
        assert!(xml_resolution_listed(&out, 1920, 1080));
        assert!(out.contains("<count>2</count>"));
        assert!(out.contains("<colour>RGB</colour>"));
    }

    #[test]
    fn xml_insert_is_idempotent() {
        let once = xml_with_resolution(SAMPLE, 800, 600, 90).unwrap();
        let twice = xml_with_resolution(&once, 800, 600, 60).unwrap();
        assert_eq!(once, twice);
    }

    #[test]
    fn xml_without_resolutions_section_is_rejected() {
        assert!(xml_with_resolution("<vdd_settings/>", 800, 600, 60).is_none());
    }

    #[test]
    fn default_settings_contain_target_and_common_modes() {
        let xml = default_mtt_settings_xml(1179, 2556, 120);
        assert!(xml_resolution_listed(&xml, 1179, 2556));
        assert!(xml_resolution_listed(&xml, 1920, 1080));
        assert_eq!(xml_resolutions(&xml).len(), 10);
        assert!(xml.contains("<count>1</count>"));
    }

    #[test]
    fn refresh_is_sanitized() {
        assert_eq!(sanitize_refresh(0), 60);
        assert_eq!(sanitize_refresh(1), 60);
        assert_eq!(sanitize_refresh(59), 59);
        assert_eq!(sanitize_refresh(144), 144);
        assert_eq!(sanitize_refresh(999), 60);
    }

    #[test]
    fn multisz_parsing_matches_root_mttvdd() {
        let mut bytes = Vec::new();
        for w in r"Root\MttVDD".encode_utf16().chain([0, 0]) {
            bytes.extend_from_slice(&w.to_le_bytes());
        }
        let ids = wide_multisz_lower(&bytes);
        assert!(ids.iter().any(|id| id == r"root\mttvdd"));
    }

    #[test]
    fn mtt_detection_matches_virtualdrivers_not_parsec() {
        assert!(is_mtt_device("Virtual Display Driver", r"ROOT\MTTVDD"));
        assert!(is_mtt_device("MttVdd", ""));
        assert!(!is_mtt_device(
            "Parsec Virtual Display Adapter",
            r"Root\ParsecVDD"
        ));
        assert!(!is_mtt_device("IddSampleDriver", ""));
    }
}
