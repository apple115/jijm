#![cfg(windows)]

use crate::proto::VirtualDisplaySpec;
use anyhow::{bail, Result};
use std::collections::HashMap;
use std::mem::size_of;
use std::sync::Mutex;
use windows::core::PCWSTR;
use windows::Win32::Graphics::Gdi::{
    ChangeDisplaySettingsExW, EnumDisplayDevicesW, EnumDisplaySettingsW, CDS_UPDATEREGISTRY,
    DEVMODEW, DISPLAY_DEVICEW, DISPLAY_DEVICE_ACTIVE, DISP_CHANGE_SUCCESSFUL, DM_PELSHEIGHT,
    DM_PELSWIDTH, ENUM_CURRENT_SETTINGS,
};

const KNOWN_VDD_SIGNATURES: &[&str] = &[
    "virtual display driver",
    "iddsampledriver",
    "parsec virtual display",
    "mttvdd",
    "sudomaker",
    "indirect display",
];

#[derive(Debug, Clone)]
pub struct VddInfo {
    pub device_name: String,
    pub display_id: u32,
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

/// Scans active Windows display adapters for a known open-source IddCx VDD.
pub fn detect_vdd() -> Option<VddInfo> {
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
        if (dd.StateFlags & DISPLAY_DEVICE_ACTIVE) == 0 {
            continue;
        }
        let dev_string = wide_to_string(&dd.DeviceString).to_ascii_lowercase();
        let dev_id = wide_to_string(&dd.DeviceID).to_ascii_lowercase();
        if KNOWN_VDD_SIGNATURES
            .iter()
            .any(|sig| dev_string.contains(sig) || dev_id.contains(sig))
        {
            return Some(VddInfo {
                device_name: wide_to_string(&dd.DeviceName),
                display_id: dev_idx, // 1-based display index
            });
        }
    }
    None
}

pub fn set_virtual_display(spec: &VirtualDisplaySpec) -> Result<u32> {
    let vdd = detect_vdd().ok_or_else(|| anyhow::anyhow!("no IddCx virtual display driver found"))?;
    let wide_name: Vec<u16> = vdd.device_name.encode_utf16().chain(Some(0)).collect();

    let mut current = DEVMODEW {
        dmSize: size_of::<DEVMODEW>() as u16,
        ..Default::default()
    };
    let ok = unsafe {
        EnumDisplaySettingsW(
            PCWSTR(wide_name.as_ptr()),
            ENUM_CURRENT_SETTINGS,
            &mut current,
        )
        .as_bool()
    };
    if !ok {
        bail!("failed to query current display mode for {}", vdd.device_name);
    }

    let scale = if spec.scale == 0 { 1 } else { spec.scale.min(2) };
    let target_w = (spec.width * scale).clamp(640, 4096);
    let target_h = (spec.height * scale).clamp(480, 4096);

    let mut next = current;
    next.dmFields = DM_PELSWIDTH | DM_PELSHEIGHT;
    next.dmPelsWidth = target_w;
    next.dmPelsHeight = target_h;

    let res = unsafe {
        ChangeDisplaySettingsExW(
            PCWSTR(wide_name.as_ptr()),
            Some(&next),
            None,
            CDS_UPDATEREGISTRY,
            None,
        )
    };
    if res != DISP_CHANGE_SUCCESSFUL {
        bail!("ChangeDisplaySettingsExW failed with code {}", res.0);
    }

    if let Ok(mut guard) = saved_modes().lock() {
        guard
            .entry(vdd.display_id)
            .or_insert((vdd.device_name.clone(), current));
    }
    Ok(vdd.display_id)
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
