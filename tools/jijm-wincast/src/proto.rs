use anyhow::{bail, Result};
use serde::{Deserialize, Serialize};
use std::io::{Read, Write};

pub const WINCAST_FRAME_HEADER_BYTES: usize = 33;
pub const WINCAST_MAX_FRAME_BYTES: usize = 16 << 20;

pub const WINCAST_FLAG_KEYFRAME: u8 = 1 << 0;
pub const WINCAST_FLAG_HEVC: u8 = 1 << 1;

mod base64_opt {
    use base64::engine::general_purpose::STANDARD;
    use base64::Engine;
    use serde::{Deserialize, Deserializer, Serializer};

    pub fn serialize<S>(val: &Option<Vec<u8>>, s: S) -> Result<S::Ok, S::Error>
    where
        S: Serializer,
    {
        match val {
            Some(bytes) if !bytes.is_empty() => s.serialize_str(&STANDARD.encode(bytes)),
            _ => s.serialize_none(),
        }
    }

    pub fn deserialize<'de, D>(d: D) -> Result<Option<Vec<u8>>, D::Error>
    where
        D: Deserializer<'de>,
    {
        let opt = Option::<String>::deserialize(d)?;
        match opt {
            None => Ok(None),
            Some(text) if text.is_empty() => Ok(None),
            Some(text) => STANDARD
                .decode(text.as_bytes())
                .map(Some)
                .map_err(serde::de::Error::custom),
        }
    }
}

#[derive(Debug, Clone, Copy, Serialize, Deserialize, PartialEq)]
pub struct Region {
    pub x: f64,
    pub y: f64,
    pub width: f64,
    pub height: f64,
}

impl Default for Region {
    fn default() -> Self {
        Self {
            x: 0.0,
            y: 0.0,
            width: 1.0,
            height: 1.0,
        }
    }
}

#[derive(Debug, Clone, Copy, Serialize, Deserialize, PartialEq)]
pub struct Viewport {
    pub region: Region,
    pub pixels_wide: u32,
    pub pixels_high: u32,
}

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub struct CropAndScale {
    pub src_x: u32,
    pub src_y: u32,
    pub src_w: u32,
    pub src_h: u32,
    pub out_w: u32,
    pub out_h: u32,
}

/// Computes pixel-exact GPU crop rectangle and even-aligned output dimensions.
/// Never upscales beyond cropped native source pixels so text stays 1:1 sharp.
pub fn compute_crop_and_scale(
    source_w: u32,
    source_h: u32,
    max_width: u32,
    viewport: Option<Viewport>,
) -> CropAndScale {
    let sw = source_w.max(16);
    let sh = source_h.max(16);

    if let Some(vp) = viewport {
        let r = vp.region;
        if r.width >= 0.15
            && r.height >= 0.15
            && r.x >= 0.0
            && r.y >= 0.0
            && r.x + r.width <= 1.001
            && r.y + r.height <= 1.001
            && vp.pixels_wide >= 16
            && vp.pixels_high >= 16
        {
            let sx = ((r.x * sw as f64).round() as u32).min(sw.saturating_sub(16));
            let sy = ((r.y * sh as f64).round() as u32).min(sh.saturating_sub(16));
            let cw = ((r.width * sw as f64).round() as u32)
                .clamp(16, sw.saturating_sub(sx));
            let ch = ((r.height * sh as f64).round() as u32)
                .clamp(16, sh.saturating_sub(sy));
            let scale = (vp.pixels_wide as f64 / cw as f64)
                .min(vp.pixels_high as f64 / ch as f64)
                .min(1.0);
            let out_w = (((cw as f64 * scale) as u32) & !1).max(16);
            let out_h = (((ch as f64 * scale) as u32) & !1).max(16);
            return CropAndScale {
                src_x: sx,
                src_y: sy,
                src_w: cw,
                src_h: ch,
                out_w,
                out_h,
            };
        }
    }

    let cap_w = if max_width >= 16 { max_width } else { sw };
    let scale = (cap_w as f64 / sw as f64).min(1.0);
    let out_w = (((sw as f64 * scale) as u32) & !1).max(16);
    let out_h = (((sh as f64 * scale) as u32) & !1).max(16);
    CropAndScale {
        src_x: 0,
        src_y: 0,
        src_w: sw,
        src_h: sh,
        out_w,
        out_h,
    }
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct VirtualDisplaySpec {
    pub width: u32,
    pub height: u32,
    #[serde(default)]
    pub scale: u32,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Input {
    pub action: String,
    #[serde(default)]
    pub seq: u64,
    #[serde(default)]
    pub x: f64,
    #[serde(default)]
    pub y: f64,
    #[serde(default)]
    pub dx: f64,
    #[serde(default)]
    pub dy: f64,
    #[serde(default)]
    pub text: String,
    #[serde(default)]
    pub key: String,
    #[serde(default)]
    pub modifiers: u8,
    #[serde(default)]
    pub viewport: Option<Viewport>,
    #[serde(default)]
    pub window_id: u32,
    #[serde(default)]
    pub bundle_id: String,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct Command {
    #[serde(default)]
    pub id: u64,
    pub t: String,
    #[serde(default)]
    pub pipe: String,
    #[serde(default)]
    pub window_id: u32,
    #[serde(default)]
    pub display_id: u32,
    #[serde(default)]
    pub fps: u32,
    #[serde(default)]
    pub max_width: u32,
    #[serde(default)]
    pub bitrate: u32,
    #[serde(default)]
    pub codec: String,
    #[serde(default)]
    pub hide_cursor: bool,
    #[serde(default)]
    pub viewport: Option<Viewport>,
    #[serde(default)]
    pub skip_mod: u32,
    #[serde(default)]
    pub input: Option<Input>,
    #[serde(default)]
    pub virtual_spec: Option<VirtualDisplaySpec>,
}

// Custom alias for "virtual" since `virtual` is a reserved keyword in Rust.
#[derive(Debug, Clone, Deserialize)]
pub struct RawCommand {
    #[serde(default)]
    pub id: u64,
    pub t: String,
    #[serde(default)]
    pub pipe: String,
    #[serde(default)]
    pub window_id: u32,
    #[serde(default)]
    pub display_id: u32,
    #[serde(default)]
    pub fps: u32,
    #[serde(default)]
    pub max_width: u32,
    #[serde(default)]
    pub bitrate: u32,
    #[serde(default)]
    pub codec: String,
    #[serde(default)]
    pub hide_cursor: bool,
    #[serde(default)]
    pub viewport: Option<Viewport>,
    #[serde(default)]
    pub skip_mod: u32,
    #[serde(default)]
    pub input: Option<Input>,
    #[serde(rename = "virtual", default)]
    pub virtual_spec: Option<VirtualDisplaySpec>,
}

impl From<RawCommand> for Command {
    fn from(r: RawCommand) -> Self {
        Self {
            id: r.id,
            t: r.t,
            pipe: r.pipe,
            window_id: r.window_id,
            display_id: r.display_id,
            fps: r.fps,
            max_width: r.max_width,
            bitrate: r.bitrate,
            codec: r.codec,
            hide_cursor: r.hide_cursor,
            viewport: r.viewport,
            skip_mod: r.skip_mod,
            input: r.input,
            virtual_spec: r.virtual_spec,
        }
    }
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct ProbeResult {
    pub hardware_h264: bool,
    pub hardware_hevc: bool,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub encoder_name: String,
    pub has_vdd: bool,
    #[serde(skip_serializing_if = "is_zero_u32", default)]
    pub vdd_display_id: u32,
    pub elevated: bool,
    pub dpi_aware: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct WindowInfo {
    pub id: u32,
    pub title: String,
    pub owner: String,
    #[serde(with = "base64_opt", skip_serializing_if = "Option::is_none", default)]
    pub preview: Option<Vec<u8>>,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct AppInfo {
    pub bundle_id: String,
    pub name: String,
    #[serde(with = "base64_opt", skip_serializing_if = "Option::is_none", default)]
    pub icon: Option<Vec<u8>>,
    pub running: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize)]
pub struct CursorShape {
    #[serde(skip_serializing_if = "is_zero_i32", default)]
    pub seed: i32,
    #[serde(with = "base64_opt", skip_serializing_if = "Option::is_none", default)]
    pub png: Option<Vec<u8>>,
    pub width: f64,
    pub height: f64,
    pub hot_x: f64,
    pub hot_y: f64,
    pub scale: f64,
    #[serde(skip_serializing_if = "is_false", default)]
    pub hidden: bool,
}

#[derive(Debug, Clone, Serialize, Deserialize, Default)]
pub struct Event {
    #[serde(skip_serializing_if = "is_zero_u64", default)]
    pub id: u64,
    pub t: String,
    #[serde(skip_serializing_if = "is_false", default)]
    pub ok: bool,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub error: String,
    #[serde(skip_serializing_if = "String::is_empty", default)]
    pub status: String,
    #[serde(skip_serializing_if = "Option::is_none", default)]
    pub probe: Option<ProbeResult>,
    #[serde(skip_serializing_if = "Option::is_none", default)]
    pub windows: Option<Vec<WindowInfo>>,
    #[serde(skip_serializing_if = "Option::is_none", default)]
    pub apps: Option<Vec<AppInfo>>,
    #[serde(skip_serializing_if = "Option::is_none", default)]
    pub frontmost: Option<WindowInfo>,
    #[serde(skip_serializing_if = "Option::is_none", default)]
    pub cursor: Option<CursorShape>,
    #[serde(skip_serializing_if = "is_zero_u32", default)]
    pub display_id: u32,
}

#[allow(dead_code)]
impl Event {
    pub fn ok(id: u64, t: &str) -> Self {
        Self {
            id,
            t: t.to_string(),
            ok: true,
            ..Default::default()
        }
    }

    pub fn err(id: u64, t: &str, msg: impl Into<String>) -> Self {
        Self {
            id,
            t: t.to_string(),
            ok: false,
            error: msg.into(),
            ..Default::default()
        }
    }
}

fn is_zero_u64(v: &u64) -> bool {
    *v == 0
}
fn is_zero_u32(v: &u32) -> bool {
    *v == 0
}
fn is_zero_i32(v: &i32) -> bool {
    *v == 0
}
fn is_false(v: &bool) -> bool {
    !*v
}

#[derive(Debug, Clone, PartialEq)]
pub struct FramePacket {
    pub data: Vec<u8>,
    pub width: u32,
    pub height: u32,
    pub keyframe: bool,
    pub hevc: bool,
    pub source_aspect: f32,
    pub region: Region,
}

/// Serializes one video access unit with the exact 33-byte binary header shared
/// with `internal/screencast/wincast_proto.go`.
pub fn write_wincast_frame<W: Write>(w: &mut W, frame: &FramePacket) -> Result<()> {
    if frame.data.len() > WINCAST_MAX_FRAME_BYTES {
        bail!("frame payload {} exceeds limit", frame.data.len());
    }
    let mut hdr = [0u8; WINCAST_FRAME_HEADER_BYTES];
    hdr[0..4].copy_from_slice(&(frame.data.len() as u32).to_be_bytes());
    let mut flags = 0u8;
    if frame.keyframe {
        flags |= WINCAST_FLAG_KEYFRAME;
    }
    if frame.hevc {
        flags |= WINCAST_FLAG_HEVC;
    }
    hdr[4] = flags;
    hdr[5..9].copy_from_slice(&frame.width.to_be_bytes());
    hdr[9..13].copy_from_slice(&frame.height.to_be_bytes());
    hdr[13..17].copy_from_slice(&frame.source_aspect.to_be_bytes());
    hdr[17..21].copy_from_slice(&(frame.region.x as f32).to_be_bytes());
    hdr[21..25].copy_from_slice(&(frame.region.y as f32).to_be_bytes());
    hdr[25..29].copy_from_slice(&(frame.region.width as f32).to_be_bytes());
    hdr[29..33].copy_from_slice(&(frame.region.height as f32).to_be_bytes());

    w.write_all(&hdr)?;
    if !frame.data.is_empty() {
        w.write_all(&frame.data)?;
    }
    Ok(())
}

pub fn read_wincast_frame<R: Read>(r: &mut R) -> Result<FramePacket> {
    let mut hdr = [0u8; WINCAST_FRAME_HEADER_BYTES];
    r.read_exact(&mut hdr)?;
    let n = u32::from_be_bytes(hdr[0..4].try_into().unwrap()) as usize;
    if n > WINCAST_MAX_FRAME_BYTES {
        bail!("frame payload {} exceeds limit", n);
    }
    let mut data = vec![0u8; n];
    if n > 0 {
        r.read_exact(&mut data)?;
    }
    let flags = hdr[4];
    Ok(FramePacket {
        data,
        width: u32::from_be_bytes(hdr[5..9].try_into().unwrap()),
        height: u32::from_be_bytes(hdr[9..13].try_into().unwrap()),
        keyframe: (flags & WINCAST_FLAG_KEYFRAME) != 0,
        hevc: (flags & WINCAST_FLAG_HEVC) != 0,
        source_aspect: f32::from_be_bytes(hdr[13..17].try_into().unwrap()),
        region: Region {
            x: f32::from_be_bytes(hdr[17..21].try_into().unwrap()) as f64,
            y: f32::from_be_bytes(hdr[21..25].try_into().unwrap()) as f64,
            width: f32::from_be_bytes(hdr[25..29].try_into().unwrap()) as f64,
            height: f32::from_be_bytes(hdr[29..33].try_into().unwrap()) as f64,
        },
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::io::Cursor;

    #[test]
    fn binary_frame_roundtrip_matches_go_layout() {
        let pkt = FramePacket {
            data: vec![0, 0, 0, 4, 0x40, 0x01, 0x0c, 0x01],
            width: 2560,
            height: 1440,
            keyframe: true,
            hevc: true,
            source_aspect: 16.0 / 9.0,
            region: Region {
                x: 0.25,
                y: 0.5,
                width: 0.5,
                height: 0.5,
            },
        };
        let mut buf = Vec::new();
        write_wincast_frame(&mut buf, &pkt).unwrap();
        assert_eq!(buf.len(), WINCAST_FRAME_HEADER_BYTES + pkt.data.len());
        assert_eq!(&buf[0..4], &8u32.to_be_bytes());
        assert_eq!(buf[4], WINCAST_FLAG_KEYFRAME | WINCAST_FLAG_HEVC);

        let decoded = read_wincast_frame(&mut Cursor::new(buf)).unwrap();
        assert_eq!(decoded.data, pkt.data);
        assert_eq!(decoded.width, 2560);
        assert_eq!(decoded.height, 1440);
        assert!(decoded.keyframe);
        assert!(decoded.hevc);
        assert!((decoded.source_aspect - (16.0 / 9.0)).abs() < 1e-5);
        assert!((decoded.region.x - 0.25).abs() < 1e-5);
        assert!((decoded.region.width - 0.5).abs() < 1e-5);
    }

    #[test]
    fn parse_command_with_virtual_and_viewport() {
        let line = r#"{"id":7,"t":"start_capture","pipe":"\\\\.\\pipe\\jijm-wincast-1","fps":60,"max_width":1920,"bitrate":8000000,"codec":"hevc","viewport":{"region":{"x":0.1,"y":0.2,"width":0.5,"height":0.5},"pixels_wide":1170,"pixels_high":2532},"virtual":{"width":1000,"height":1320,"scale":2}}"#;
        let raw: RawCommand = serde_json::from_str(line).unwrap();
        let cmd: Command = raw.into();
        assert_eq!(cmd.id, 7);
        assert_eq!(cmd.t, "start_capture");
        assert_eq!(cmd.codec, "hevc");
        assert_eq!(cmd.viewport.unwrap().pixels_wide, 1170);
        assert_eq!(cmd.virtual_spec.unwrap().width, 1000);
    }

    #[test]
    fn cursor_event_encodes_png_as_base64_for_go() {
        let ev = Event {
            t: "cursor".into(),
            cursor: Some(CursorShape {
                seed: 42,
                png: Some(vec![0x89, 0x50, 0x4E, 0x47]),
                width: 32.0,
                height: 32.0,
                hot_x: 1.0,
                hot_y: 1.0,
                scale: 1.0,
                hidden: false,
            }),
            ..Default::default()
        };
        let text = serde_json::to_string(&ev).unwrap();
        assert!(text.contains(r#""png":"iVBORw==""#), "json was: {}", text);
    }

    #[test]
    fn viewport_crop_preserves_native_pixels_without_upscaling() {
        // 4K screen, 25% viewport crop (960x540), phone wants 1170x2532 -> output stays 960x540 (1:1 sharp).
        let cs = compute_crop_and_scale(
            3840,
            2160,
            1920,
            Some(Viewport {
                region: Region {
                    x: 0.25,
                    y: 0.25,
                    width: 0.25,
                    height: 0.25,
                },
                pixels_wide: 1170,
                pixels_high: 2532,
            }),
        );
        assert_eq!(cs.src_x, 960);
        assert_eq!(cs.src_y, 540);
        assert_eq!(cs.src_w, 960);
        assert_eq!(cs.src_h, 540);
        assert_eq!(cs.out_w, 960);
        assert_eq!(cs.out_h, 540);
    }
}
