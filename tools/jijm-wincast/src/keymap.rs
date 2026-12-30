/// Cross-platform Windows Virtual-Key mapping and virtual-desktop coordinate
/// math shared by `input_cursor.rs` and unit tests.

pub const VK_BACK: u16 = 0x08;
pub const VK_TAB: u16 = 0x09;
pub const VK_RETURN: u16 = 0x0D;
pub const VK_SHIFT: u16 = 0x10;
pub const VK_CONTROL: u16 = 0x11;
pub const VK_MENU: u16 = 0x12; // Alt
pub const VK_ESCAPE: u16 = 0x1B;
pub const VK_SPACE: u16 = 0x20;
pub const VK_LEFT: u16 = 0x25;
pub const VK_UP: u16 = 0x26;
pub const VK_RIGHT: u16 = 0x27;
pub const VK_DOWN: u16 = 0x28;
pub const VK_PRIOR: u16 = 0x21;
pub const VK_NEXT: u16 = 0x22;
pub const VK_END: u16 = 0x23;
pub const VK_HOME: u16 = 0x24;
pub const VK_DELETE: u16 = 0x2E;
pub const VK_INSERT: u16 = 0x2D;
pub const VK_F1: u16 = 0x70;
pub const VK_F2: u16 = 0x71;
pub const VK_F3: u16 = 0x72;
pub const VK_F4: u16 = 0x73;
pub const VK_F5: u16 = 0x74;
pub const VK_F6: u16 = 0x75;
pub const VK_F7: u16 = 0x76;
pub const VK_F8: u16 = 0x77;
pub const VK_F9: u16 = 0x78;
pub const VK_F10: u16 = 0x79;
pub const VK_F11: u16 = 0x7A;
pub const VK_F12: u16 = 0x7B;
pub const VK_OEM_1: u16 = 0xBA; // ;:
pub const VK_OEM_PLUS: u16 = 0xBB; // =+
pub const VK_OEM_COMMA: u16 = 0xBC; // ,<
pub const VK_OEM_MINUS: u16 = 0xBD; // -_
pub const VK_OEM_PERIOD: u16 = 0xBE; // .>
pub const VK_OEM_2: u16 = 0xBF; // /?
pub const VK_OEM_3: u16 = 0xC0; // `~
pub const VK_OEM_4: u16 = 0xDB; // [{
pub const VK_OEM_5: u16 = 0xDC; // \|
pub const VK_OEM_6: u16 = 0xDD; // ]}
pub const VK_OEM_7: u16 = 0xDE; // '"

pub const MOD_CTRL: u8 = 1 << 0;
pub const MOD_SHIFT: u8 = 1 << 1;
pub const MOD_ALT: u8 = 1 << 2;
pub const MOD_CMD: u8 = 1 << 3;

#[derive(Debug, Clone, PartialEq, Eq)]
pub struct ResolvedWinKey {
    pub vk: u16,
    pub extended: bool,
    pub modifiers: Vec<u16>,
}

/// Resolves a jijm `input.Key` + modifier bitmask into Windows VK codes.
/// Mac Command (`cmd+*` or `MOD_CMD` bit) automatically maps to `VK_CONTROL`
/// so iOS/iPad clipboard and undo shortcuts work natively on Windows.
pub fn resolve_win_key(key: &str, mod_bits: u8) -> Option<ResolvedWinKey> {
    let mut ctrl = (mod_bits & (MOD_CTRL | MOD_CMD)) != 0;
    let shift = (mod_bits & MOD_SHIFT) != 0;
    let alt = (mod_bits & MOD_ALT) != 0;

    let (vk, extended) = match key {
        "enter" => (VK_RETURN, false),
        "backspace" => (VK_BACK, false),
        "esc" => (VK_ESCAPE, false),
        "tab" => (VK_TAB, false),
        "left" => (VK_LEFT, true),
        "right" => (VK_RIGHT, true),
        "up" => (VK_UP, true),
        "down" => (VK_DOWN, true),
        "delete" => (VK_DELETE, true),
        "insert" => (VK_INSERT, true),
        "home" => (VK_HOME, true),
        "end" => (VK_END, true),
        "pageup" => (VK_PRIOR, true),
        "pagedown" => (VK_NEXT, true),
        "f1" => (VK_F1, false),
        "f2" => (VK_F2, false),
        "f3" => (VK_F3, false),
        "f4" => (VK_F4, false),
        "f5" => (VK_F5, false),
        "f6" => (VK_F6, false),
        "f7" => (VK_F7, false),
        "f8" => (VK_F8, false),
        "f9" => (VK_F9, false),
        "f10" => (VK_F10, false),
        "f11" => (VK_F11, false),
        "f12" => (VK_F12, false),
        "cmd+a" => {
            ctrl = true;
            (b'A' as u16, false)
        }
        "cmd+c" => {
            ctrl = true;
            (b'C' as u16, false)
        }
        "cmd+v" => {
            ctrl = true;
            (b'V' as u16, false)
        }
        "cmd+z" => {
            ctrl = true;
            (b'Z' as u16, false)
        }
        " " => (VK_SPACE, false),
        ";" => (VK_OEM_1, false),
        "=" => (VK_OEM_PLUS, false),
        "," => (VK_OEM_COMMA, false),
        "-" => (VK_OEM_MINUS, false),
        "." => (VK_OEM_PERIOD, false),
        "/" => (VK_OEM_2, false),
        "`" => (VK_OEM_3, false),
        "[" => (VK_OEM_4, false),
        "\\" => (VK_OEM_5, false),
        "]" => (VK_OEM_6, false),
        "'" => (VK_OEM_7, false),
        s if s.len() == 1 => {
            let b = s.as_bytes()[0];
            if b.is_ascii_lowercase() {
                (b.to_ascii_uppercase() as u16, false)
            } else if b.is_ascii_digit() {
                (b as u16, false)
            } else {
                return None;
            }
        }
        _ => return None,
    };

    let mut modifiers = Vec::new();
    if ctrl {
        modifiers.push(VK_CONTROL);
    }
    if shift {
        modifiers.push(VK_SHIFT);
    }
    if alt {
        modifiers.push(VK_MENU);
    }
    Some(ResolvedWinKey {
        vk,
        extended,
        modifiers,
    })
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct ScreenRect {
    pub left: i32,
    pub top: i32,
    pub width: i32,
    pub height: i32,
}

/// Converts normalized `[0, 1]` coordinates inside `target` (e.g. a monitor or
/// window rect) into `SendInput` `MOUSEEVENTF_ABSOLUTE | MOUSEEVENTF_VIRTUALDESK`
/// coordinates in `0..=65535`, properly handling negative multi-monitor origins.
pub fn normalize_virtual_desktop_coords(
    nx: f64,
    ny: f64,
    target: ScreenRect,
    vscreen: ScreenRect,
) -> (i32, i32) {
    let clamped_x = nx.clamp(0.0, 1.0);
    let clamped_y = ny.clamp(0.0, 1.0);

    let px = target.left as f64 + clamped_x * (target.width.max(1) - 1) as f64;
    let py = target.top as f64 + clamped_y * (target.height.max(1) - 1) as f64;

    let vw = (vscreen.width.max(2) - 1) as f64;
    let vh = (vscreen.height.max(2) - 1) as f64;

    let abs_x = (((px - vscreen.left as f64) * 65535.0) / vw)
        .round()
        .clamp(0.0, 65535.0) as i32;
    let abs_y = (((py - vscreen.top as f64) * 65535.0) / vh)
        .round()
        .clamp(0.0, 65535.0) as i32;
    (abs_x, abs_y)
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn maps_mac_cmd_shortcuts_to_windows_ctrl() {
        let copy = resolve_win_key("cmd+c", 0).unwrap();
        assert_eq!(copy.vk, b'C' as u16);
        assert_eq!(copy.modifiers, vec![VK_CONTROL]);

        let cmd_s = resolve_win_key("s", MOD_CMD).unwrap();
        assert_eq!(cmd_s.vk, b'S' as u16);
        assert_eq!(cmd_s.modifiers, vec![VK_CONTROL]);

        let arrow = resolve_win_key("left", MOD_SHIFT).unwrap();
        assert_eq!(arrow.vk, VK_LEFT);
        assert!(arrow.extended);
        assert_eq!(arrow.modifiers, vec![VK_SHIFT]);
    }

    #[test]
    fn virtual_desktop_coords_handle_negative_monitor_origin() {
        // Left monitor: (-1920, 0, 1920x1080), Primary: (0, 0, 1920x1080).
        // Virtual screen spans (-1920, 0, 3840x1080).
        let vscreen = ScreenRect {
            left: -1920,
            top: 0,
            width: 3840,
            height: 1080,
        };
        let primary = ScreenRect {
            left: 0,
            top: 0,
            width: 1920,
            height: 1080,
        };
        let (x0, y0) = normalize_virtual_desktop_coords(0.0, 0.0, primary, vscreen);
        assert!((x0 - 32776).abs() <= 20, "x0={}", x0);
        assert_eq!(y0, 0);

        let (x1, y1) = normalize_virtual_desktop_coords(1.0, 1.0, primary, vscreen);
        assert_eq!(x1, 65535);
        assert_eq!(y1, 65535);

        let left_mon = ScreenRect {
            left: -1920,
            top: 0,
            width: 1920,
            height: 1080,
        };
        let (lx0, _) = normalize_virtual_desktop_coords(0.0, 0.5, left_mon, vscreen);
        assert_eq!(lx0, 0);
    }
}
