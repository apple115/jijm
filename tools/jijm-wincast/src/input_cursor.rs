#![cfg(windows)]

use crate::keymap::{normalize_virtual_desktop_coords, resolve_win_key, ScreenRect};
use crate::png_util::encode_bgra_png;
use crate::proto::{CursorShape, Input};
use crate::windows_apps::open_app_deelevated;
use anyhow::{bail, Result};
use std::mem::size_of;
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Arc;
use std::thread;
use std::time::Duration;
use windows::Win32::Foundation::{HWND, RECT};
use windows::Win32::Graphics::Gdi::{
    CreateCompatibleDC, DeleteDC, DeleteObject, GetDIBits, GetObjectW, BITMAP, BITMAPINFO,
    BITMAPINFOHEADER, BI_RGB, DIB_RGB_COLORS,
};
use windows::Win32::UI::Input::KeyboardAndMouse::{
    SendInput, INPUT, INPUT_0, INPUT_KEYBOARD, INPUT_MOUSE, KEYBDINPUT, KEYEVENTF_EXTENDEDKEY,
    KEYEVENTF_KEYUP, KEYEVENTF_UNICODE, MOUSEEVENTF_ABSOLUTE, MOUSEEVENTF_HWHEEL,
    MOUSEEVENTF_LEFTDOWN, MOUSEEVENTF_LEFTUP, MOUSEEVENTF_MOVE, MOUSEEVENTF_RIGHTDOWN,
    MOUSEEVENTF_RIGHTUP, MOUSEEVENTF_VIRTUALDESK, MOUSEEVENTF_WHEEL, MOUSEINPUT, VIRTUAL_KEY,
};
use windows::Win32::UI::WindowsAndMessaging::{
    GetCursorInfo, GetIconInfo, GetSystemMetrics, GetWindowRect, IsIconic, SetForegroundWindow,
    ShowWindow, CURSORINFO, CURSOR_SHOWING, ICONINFO, SM_CXSCREEN, SM_CXVIRTUALSCREEN, SM_CYSCREEN,
    SM_CYVIRTUALSCREEN, SM_XVIRTUALSCREEN, SM_YVIRTUALSCREEN, SW_RESTORE, WHEEL_DELTA,
};

fn virtual_screen_rect() -> ScreenRect {
    unsafe {
        ScreenRect {
            left: GetSystemMetrics(SM_XVIRTUALSCREEN),
            top: GetSystemMetrics(SM_YVIRTUALSCREEN),
            width: GetSystemMetrics(SM_CXVIRTUALSCREEN).max(1),
            height: GetSystemMetrics(SM_CYVIRTUALSCREEN).max(1),
        }
    }
}

fn target_rect(window_id: u32) -> ScreenRect {
    if window_id != 0 {
        let hwnd = HWND(window_id as usize as *mut _);
        let mut rect = RECT::default();
        if unsafe { GetWindowRect(hwnd, &mut rect).is_ok() } {
            let w = rect.right - rect.left;
            let h = rect.bottom - rect.top;
            if w > 0 && h > 0 {
                return ScreenRect {
                    left: rect.left,
                    top: rect.top,
                    width: w,
                    height: h,
                };
            }
        }
    }
    unsafe {
        ScreenRect {
            left: 0,
            top: 0,
            width: GetSystemMetrics(SM_CXSCREEN).max(1),
            height: GetSystemMetrics(SM_CYSCREEN).max(1),
        }
    }
}

fn send_inputs(inputs: &[INPUT]) {
    if inputs.is_empty() {
        return;
    }
    unsafe {
        let _ = SendInput(inputs, size_of::<INPUT>() as i32);
    }
}

fn mouse_input(dx: i32, dy: i32, mouse_data: u32, flags: windows::Win32::UI::Input::KeyboardAndMouse::MOUSE_EVENT_FLAGS) -> INPUT {
    INPUT {
        r#type: INPUT_MOUSE,
        Anonymous: INPUT_0 {
            mi: MOUSEINPUT {
                dx,
                dy,
                mouseData: mouse_data,
                dwFlags: flags,
                time: 0,
                dwExtraInfo: 0,
            },
        },
    }
}

fn key_input(vk: u16, scan: u16, flags: windows::Win32::UI::Input::KeyboardAndMouse::KEYBD_EVENT_FLAGS) -> INPUT {
    INPUT {
        r#type: INPUT_KEYBOARD,
        Anonymous: INPUT_0 {
            ki: KEYBDINPUT {
                wVk: VIRTUAL_KEY(vk),
                wScan: scan,
                dwFlags: flags,
                time: 0,
                dwExtraInfo: 0,
            },
        },
    }
}

pub fn dispatch_input(window_id: u32, input: &Input) -> Result<()> {
    match input.action.as_str() {
        "show_window" => {
            if input.window_id == 0 {
                bail!("invalid window_id");
            }
            let hwnd = HWND(input.window_id as usize as *mut _);
            unsafe {
                if IsIconic(hwnd).as_bool() {
                    let _ = ShowWindow(hwnd, SW_RESTORE);
                }
                let _ = SetForegroundWindow(hwnd);
            }
            Ok(())
        }
        "open_app" => open_app_deelevated(&input.bundle_id),
        "move" | "drag" => {
            let (ax, ay) = normalize_virtual_desktop_coords(
                input.x,
                input.y,
                target_rect(window_id),
                virtual_screen_rect(),
            );
            send_inputs(&[mouse_input(
                ax,
                ay,
                0,
                MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK,
            )]);
            Ok(())
        }
        "down" => {
            let (ax, ay) = normalize_virtual_desktop_coords(
                input.x,
                input.y,
                target_rect(window_id),
                virtual_screen_rect(),
            );
            send_inputs(&[mouse_input(
                ax,
                ay,
                0,
                MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK | MOUSEEVENTF_LEFTDOWN,
            )]);
            Ok(())
        }
        "up" => {
            let (ax, ay) = normalize_virtual_desktop_coords(
                input.x,
                input.y,
                target_rect(window_id),
                virtual_screen_rect(),
            );
            send_inputs(&[mouse_input(
                ax,
                ay,
                0,
                MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK | MOUSEEVENTF_LEFTUP,
            )]);
            Ok(())
        }
        "click" => {
            let (ax, ay) = normalize_virtual_desktop_coords(
                input.x,
                input.y,
                target_rect(window_id),
                virtual_screen_rect(),
            );
            let mv = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK;
            send_inputs(&[
                mouse_input(ax, ay, 0, mv | MOUSEEVENTF_LEFTDOWN),
                mouse_input(ax, ay, 0, mv | MOUSEEVENTF_LEFTUP),
            ]);
            Ok(())
        }
        "click2" | "double" => {
            let (ax, ay) = normalize_virtual_desktop_coords(
                input.x,
                input.y,
                target_rect(window_id),
                virtual_screen_rect(),
            );
            let mv = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK;
            send_inputs(&[
                mouse_input(ax, ay, 0, mv | MOUSEEVENTF_LEFTDOWN),
                mouse_input(ax, ay, 0, mv | MOUSEEVENTF_LEFTUP),
                mouse_input(ax, ay, 0, mv | MOUSEEVENTF_LEFTDOWN),
                mouse_input(ax, ay, 0, mv | MOUSEEVENTF_LEFTUP),
            ]);
            Ok(())
        }
        "right" => {
            let (ax, ay) = normalize_virtual_desktop_coords(
                input.x,
                input.y,
                target_rect(window_id),
                virtual_screen_rect(),
            );
            let mv = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK;
            send_inputs(&[
                mouse_input(ax, ay, 0, mv | MOUSEEVENTF_RIGHTDOWN),
                mouse_input(ax, ay, 0, mv | MOUSEEVENTF_RIGHTUP),
            ]);
            Ok(())
        }
        "scroll" => {
            let (ax, ay) = normalize_virtual_desktop_coords(
                input.x,
                input.y,
                target_rect(window_id),
                virtual_screen_rect(),
            );
            let mv = MOUSEEVENTF_MOVE | MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK;
            let mut batch = vec![mouse_input(ax, ay, 0, mv)];
            if input.dy.abs() > 0.01 {
                let delta = (input.dy * WHEEL_DELTA as f64 / 3.0).round() as i32;
                batch.push(mouse_input(0, 0, delta as u32, MOUSEEVENTF_WHEEL));
            }
            if input.dx.abs() > 0.01 {
                let delta = (input.dx * WHEEL_DELTA as f64 / 3.0).round() as i32;
                batch.push(mouse_input(0, 0, delta as u32, MOUSEEVENTF_HWHEEL));
            }
            send_inputs(&batch);
            Ok(())
        }
        "text" => {
            let mut batch = Vec::with_capacity(input.text.len() * 2);
            for unit in input.text.encode_utf16() {
                batch.push(key_input(0, unit, KEYEVENTF_UNICODE));
                batch.push(key_input(0, unit, KEYEVENTF_UNICODE | KEYEVENTF_KEYUP));
            }
            send_inputs(&batch);
            Ok(())
        }
        "key" => {
            let Some(resolved) = resolve_win_key(&input.key, input.modifiers) else {
                bail!("unsupported key {}", input.key);
            };
            let mut batch = Vec::new();
            for &m in &resolved.modifiers {
                batch.push(key_input(m, 0, Default::default()));
            }
            let ext = if resolved.extended {
                KEYEVENTF_EXTENDEDKEY
            } else {
                Default::default()
            };
            batch.push(key_input(resolved.vk, 0, ext));
            batch.push(key_input(resolved.vk, 0, ext | KEYEVENTF_KEYUP));
            for &m in resolved.modifiers.iter().rev() {
                batch.push(key_input(m, 0, KEYEVENTF_KEYUP));
            }
            send_inputs(&batch);
            Ok(())
        }
        other => bail!("unsupported input action {}", other),
    }
}

/// Polls Windows cursor shape at 30Hz and emits PNG cursor updates whenever `hCursor` changes.
pub fn spawn_cursor_watcher<F>(stop: Arc<AtomicBool>, on_cursor: F) -> thread::JoinHandle<()>
where
    F: Fn(CursorShape) + Send + 'static,
{
    thread::spawn(move || {
        let mut last_handle: isize = -1;
        let mut last_visible = true;
        let mut seed: i32 = 1;
        while !stop.load(Ordering::Relaxed) {
            let mut ci = CURSORINFO {
                cbSize: size_of::<CURSORINFO>() as u32,
                ..Default::default()
            };
            let ok = unsafe { GetCursorInfo(&mut ci).is_ok() };
            if ok {
                let visible = (ci.flags.0 & CURSOR_SHOWING.0) != 0;
                let handle_val = ci.hCursor.0 as isize;
                if handle_val != last_handle || visible != last_visible {
                    last_handle = handle_val;
                    last_visible = visible;
                    seed = seed.wrapping_add(1).max(1);
                    if !visible {
                        on_cursor(CursorShape {
                            seed,
                            png: None,
                            width: 0.0,
                            height: 0.0,
                            hot_x: 0.0,
                            hot_y: 0.0,
                            scale: 1.0,
                            hidden: true,
                        });
                    } else if let Some(shape) = capture_cursor_shape(ci.hCursor, seed) {
                        on_cursor(shape);
                    }
                }
            }
            thread::sleep(Duration::from_millis(33));
        }
    })
}

fn capture_cursor_shape(
    hcursor: windows::Win32::UI::WindowsAndMessaging::HCURSOR,
    seed: i32,
) -> Option<CursorShape> {
    unsafe {
        let mut ii = ICONINFO::default();
        if GetIconInfo(hcursor.into(), &mut ii).is_err() {
            return None;
        }
        let color_bmp = ii.hbmColor;
        let mask_bmp = ii.hbmMask;
        let result = (|| -> Option<CursorShape> {
            let target_bmp = if !color_bmp.is_invalid() {
                color_bmp
            } else {
                mask_bmp
            };
            if target_bmp.is_invalid() {
                return None;
            }
            let mut bm = BITMAP::default();
            if GetObjectW(
                target_bmp,
                size_of::<BITMAP>() as i32,
                Some((&mut bm as *mut BITMAP).cast()),
            ) == 0
            {
                return None;
            }
            let w = bm.bmWidth.max(1) as u32;
            let h = if color_bmp.is_invalid() {
                (bm.bmHeight / 2).max(1) as u32
            } else {
                bm.bmHeight.max(1) as u32
            };
            let hdc = CreateCompatibleDC(None);
            if hdc.is_invalid() {
                return None;
            }
            let mut bmi = BITMAPINFO {
                bmiHeader: BITMAPINFOHEADER {
                    biSize: size_of::<BITMAPINFOHEADER>() as u32,
                    biWidth: w as i32,
                    biHeight: -(h as i32), // top-down
                    biPlanes: 1,
                    biBitCount: 32,
                    biCompression: BI_RGB.0,
                    ..Default::default()
                },
                ..Default::default()
            };
            let mut bgra = vec![0u8; (w as usize) * (h as usize) * 4];
            let lines = GetDIBits(
                hdc,
                target_bmp,
                0,
                h,
                Some(bgra.as_mut_ptr().cast()),
                &mut bmi,
                DIB_RGB_COLORS,
            );
            let _ = DeleteDC(hdc);
            if lines == 0 {
                return None;
            }
            // Monochrome mask cursors may have 0 alpha; synthesize opaque alpha on non-black pixels.
            if color_bmp.is_invalid() {
                for px in bgra.chunks_exact_mut(4) {
                    if px[0] != 0 || px[1] != 0 || px[2] != 0 {
                        px[3] = 255;
                    }
                }
            }
            let png = encode_bgra_png(w, h, &bgra).ok()?;
            Some(CursorShape {
                seed,
                png: Some(png),
                width: w as f64,
                height: h as f64,
                hot_x: ii.xHotspot as f64,
                hot_y: ii.yHotspot as f64,
                scale: 1.0,
                hidden: false,
            })
        })();

        if !color_bmp.is_invalid() {
            let _ = DeleteObject(color_bmp);
        }
        if !mask_bmp.is_invalid() {
            let _ = DeleteObject(mask_bmp);
        }
        result
    }
}
