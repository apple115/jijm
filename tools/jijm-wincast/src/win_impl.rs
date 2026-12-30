#![cfg(windows)]

use crate::capture_dxgi::{AcquireOutcome, DxgiDuplicator};
use crate::capture_wgc::WgcWindowCapture;
use crate::d3d_pipeline::{create_d3d11_device, probe_hardware, D3DVideoPipeline};
use crate::input_cursor::{dispatch_input, spawn_cursor_watcher};
use crate::proto::{
    write_wincast_frame, Command, Event, FramePacket, RawCommand, Region, Viewport,
};
use crate::vdd::{restore_virtual_display, set_virtual_display};
use crate::windows_apps::{frontmost_window, list_apps, list_windows};
use anyhow::Result;
use std::fs::OpenOptions;
use std::io::{self, BufRead, BufWriter, Write};
use std::sync::atomic::{AtomicBool, AtomicU32, Ordering};
use std::sync::{Arc, Mutex};
use std::thread;
use std::time::{Duration, Instant};
use windows::Win32::UI::HiDpi::{
    SetProcessDpiAwarenessContext, DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2,
};

struct CaptureControl {
    stop: AtomicBool,
    force_keyframe: AtomicBool,
    desired_bitrate: AtomicU32,
    skip_mod: AtomicU32,
    viewport_dirty: AtomicBool,
    viewport: Mutex<Option<Viewport>>,
}

struct ActiveCapture {
    ctrl: Arc<CaptureControl>,
    join: Option<thread::JoinHandle<()>>,
}

impl ActiveCapture {
    fn stop(&mut self) {
        self.ctrl.stop.store(true, Ordering::SeqCst);
        if let Some(j) = self.join.take() {
            let _ = j.join();
        }
    }
}

pub fn run() -> Result<()> {
    let dpi_aware = unsafe {
        SetProcessDpiAwarenessContext(DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2).is_ok()
    };

    let stdout = Arc::new(Mutex::new(io::stdout()));
    let emit = {
        let stdout = Arc::clone(&stdout);
        move |ev: Event| {
            if let Ok(line) = serde_json::to_string(&ev) {
                if let Ok(mut out) = stdout.lock() {
                    let _ = writeln!(out, "{}", line);
                    let _ = out.flush();
                }
            }
        }
    };

    let cursor_stop = Arc::new(AtomicBool::new(false));
    let cursor_emit = emit.clone();
    let cursor_thread = spawn_cursor_watcher(Arc::clone(&cursor_stop), move |shape| {
        cursor_emit(Event {
            t: "cursor".into(),
            cursor: Some(shape),
            ..Default::default()
        });
    });

    let mut active: Option<ActiveCapture> = None;
    let stdin = io::stdin();
    for line in stdin.lock().lines() {
        let Ok(line) = line else {
            break;
        };
        let trimmed = line.trim();
        if trimmed.is_empty() {
            continue;
        }
        let raw: RawCommand = match serde_json::from_str(trimmed) {
            Ok(c) => c,
            Err(err) => {
                emit(Event::err(0, "error", format!("bad command: {}", err)));
                continue;
            }
        };
        let cmd: Command = raw.into();
        match cmd.t.as_str() {
            "probe" => {
                let mut ev = Event::ok(cmd.id, "probe");
                ev.probe = Some(probe_hardware(dpi_aware));
                emit(ev);
            }
            "list_windows" => {
                let mut ev = Event::ok(cmd.id, "list_windows");
                ev.windows = Some(list_windows());
                emit(ev);
            }
            "list_apps" => {
                let mut ev = Event::ok(cmd.id, "list_apps");
                ev.apps = Some(list_apps());
                emit(ev);
            }
            "frontmost_window" => {
                let mut ev = Event::ok(cmd.id, "frontmost_window");
                ev.frontmost = frontmost_window();
                emit(ev);
            }
            "set_virtual_display" => match cmd.virtual_spec.as_ref() {
                Some(spec) => match set_virtual_display(spec) {
                    Ok(display_id) => {
                        let mut ev = Event::ok(cmd.id, "set_virtual_display");
                        ev.display_id = display_id;
                        emit(ev);
                    }
                    Err(err) => emit(Event::err(cmd.id, "set_virtual_display", err.to_string())),
                },
                None => emit(Event::err(
                    cmd.id,
                    "set_virtual_display",
                    "missing virtual spec",
                )),
            },
            "restore_virtual_display" => {
                restore_virtual_display(cmd.display_id);
                emit(Event::ok(cmd.id, "restore_virtual_display"));
            }
            "start_capture" => {
                if let Some(mut prev) = active.take() {
                    prev.stop();
                }
                match spawn_capture(cmd.clone(), emit.clone()) {
                    Ok(cap) => {
                        active = Some(cap);
                        emit(Event::ok(cmd.id, "start_capture"));
                    }
                    Err(err) => emit(Event::err(cmd.id, "start_capture", err.to_string())),
                }
            }
            "stop_capture" => {
                if let Some(mut prev) = active.take() {
                    prev.stop();
                }
                emit(Event::ok(cmd.id, "stop_capture"));
            }
            "force_keyframe" => {
                if let Some(cap) = &active {
                    cap.ctrl.force_keyframe.store(true, Ordering::SeqCst);
                }
            }
            "set_bitrate" => {
                if let Some(cap) = &active {
                    if cmd.bitrate > 0 {
                        cap.ctrl
                            .desired_bitrate
                            .store(cmd.bitrate, Ordering::SeqCst);
                    }
                }
            }
            "set_skip_mod" => {
                if let Some(cap) = &active {
                    cap.ctrl
                        .skip_mod
                        .store(cmd.skip_mod.max(1), Ordering::SeqCst);
                }
            }
            "set_viewport" => {
                if let Some(cap) = &active {
                    if let Ok(mut vp) = cap.ctrl.viewport.lock() {
                        *vp = cmd.viewport;
                        cap.ctrl.viewport_dirty.store(true, Ordering::SeqCst);
                    }
                }
            }
            "input" => {
                if let Some(inp) = &cmd.input {
                    let _ = dispatch_input(cmd.window_id, cmd.display_id, inp);
                }
            }
            other => {
                emit(Event::err(
                    cmd.id,
                    other,
                    format!("unknown command: {}", other),
                ));
            }
        }
    }

    if let Some(mut prev) = active.take() {
        prev.stop();
    }
    cursor_stop.store(true, Ordering::SeqCst);
    let _ = cursor_thread.join();
    Ok(())
}

fn spawn_capture<F>(cmd: Command, emit: F) -> Result<ActiveCapture>
where
    F: Fn(Event) + Send + 'static,
{
    if cmd.pipe.is_empty() {
        anyhow::bail!("missing named pipe path");
    }
    let pipe_file = OpenOptions::new().write(true).open(&cmd.pipe)?;
    let ctrl = Arc::new(CaptureControl {
        stop: AtomicBool::new(false),
        force_keyframe: AtomicBool::new(true),
        desired_bitrate: AtomicU32::new(0),
        skip_mod: AtomicU32::new(cmd.skip_mod.max(1)),
        viewport_dirty: AtomicBool::new(false),
        viewport: Mutex::new(cmd.viewport),
    });

    let thread_ctrl = Arc::clone(&ctrl);
    let join = thread::spawn(move || {
        if let Err(err) = capture_loop(cmd, pipe_file, thread_ctrl, emit) {
            eprintln!("jijm-wincast capture loop stopped: {err:#}");
        }
    });

    Ok(ActiveCapture {
        ctrl,
        join: Some(join),
    })
}

fn capture_loop<F>(
    cmd: Command,
    pipe_file: std::fs::File,
    ctrl: Arc<CaptureControl>,
    emit: F,
) -> Result<()>
where
    F: Fn(Event),
{
    let mut writer = BufWriter::with_capacity(512 * 1024, pipe_file);
    let req_fps = if cmd.fps == 0 { 60 } else { cmd.fps.clamp(15, 60) };
    let bitrate = if cmd.bitrate == 0 {
        8_000_000
    } else {
        cmd.bitrate
    };

    enum CaptureSource {
        Dxgi(DxgiDuplicator),
        Wgc {
            wgc: WgcWindowCapture,
            device: windows::Win32::Graphics::Direct3D11::ID3D11Device,
            ctx: windows::Win32::Graphics::Direct3D11::ID3D11DeviceContext,
        },
    }

    let build_source = || -> Result<CaptureSource> {
        if cmd.window_id != 0 {
            let (device, ctx) = create_d3d11_device()?;
            let wgc = WgcWindowCapture::new(&device, cmd.window_id, cmd.hide_cursor)?;
            Ok(CaptureSource::Wgc { wgc, device, ctx })
        } else {
            Ok(CaptureSource::Dxgi(DxgiDuplicator::new(cmd.display_id)?))
        }
    };

    let mut source = build_source()?;
    let (mut device, mut ctx, mut src_w, mut src_h) = match &source {
        CaptureSource::Dxgi(d) => (d.device.clone(), d.ctx.clone(), d.width, d.height),
        CaptureSource::Wgc { wgc, device, ctx } => {
            (device.clone(), ctx.clone(), wgc.width, wgc.height)
        }
    };

    let mut cur_viewport = ctrl.viewport.lock().ok().and_then(|g| *g);
    let mut pipeline = D3DVideoPipeline::new(
        device.clone(),
        ctx.clone(),
        src_w,
        src_h,
        cmd.max_width,
        cur_viewport,
        req_fps,
        bitrate,
        &cmd.codec,
    )?;
    if !pipeline.hardware {
        emit(Event {
            t: "status".into(),
            status: format!(
                "software_encoder_fallback: {} (capped to 1080p@{}fps)",
                pipeline.encoder_name, pipeline.fps
            ),
            ..Default::default()
        });
    }

    let mut frame_interval = Duration::from_secs_f64(1.0 / pipeline.fps as f64);
    let mut frame_counter: u64 = 0;

    while !ctrl.stop.load(Ordering::Relaxed) {
        let tick_start = Instant::now();

        let next_tex = match &mut source {
            CaptureSource::Dxgi(d) => match d.acquire_texture(16)? {
                AcquireOutcome::Frame(t) => Some(t),
                AcquireOutcome::Timeout => None,
                AcquireOutcome::AccessLost => {
                    // UAC / lock screen / mode change: retry with 250ms backoff until desktop returns.
                    thread::sleep(Duration::from_millis(250));
                    let _ = d.try_recreate_duplication();
                    ctrl.force_keyframe.store(true, Ordering::SeqCst);
                    continue;
                }
                AcquireOutcome::DeviceRemoved => {
                    thread::sleep(Duration::from_millis(300));
                    if let Ok(rebuilt) = build_source() {
                        source = rebuilt;
                        let (nd, nc, nw, nh) = match &source {
                            CaptureSource::Dxgi(dx) => {
                                (dx.device.clone(), dx.ctx.clone(), dx.width, dx.height)
                            }
                            CaptureSource::Wgc { wgc, device, ctx } => {
                                (device.clone(), ctx.clone(), wgc.width, wgc.height)
                            }
                        };
                        device = nd;
                        ctx = nc;
                        src_w = nw;
                        src_h = nh;
                        cur_viewport = ctrl.viewport.lock().ok().and_then(|g| *g);
                        if let Ok(p) = D3DVideoPipeline::new(
                            device.clone(),
                            ctx.clone(),
                            src_w,
                            src_h,
                            cmd.max_width,
                            cur_viewport,
                            req_fps,
                            bitrate,
                            &cmd.codec,
                        ) {
                            frame_interval = Duration::from_secs_f64(1.0 / p.fps as f64);
                            pipeline = p;
                        }
                        ctrl.force_keyframe.store(true, Ordering::SeqCst);
                    }
                    continue;
                }
            },
            CaptureSource::Wgc { wgc, .. } => wgc.try_acquire_texture()?,
        };
        let (new_w, new_h) = match &source {
            CaptureSource::Dxgi(d) => (d.width, d.height),
            CaptureSource::Wgc { wgc, .. } => (wgc.width, wgc.height),
        };

        let vp_changed = ctrl.viewport_dirty.swap(false, Ordering::SeqCst);
        if vp_changed || new_w != src_w || new_h != src_h {
            src_w = new_w;
            src_h = new_h;
            cur_viewport = ctrl.viewport.lock().ok().and_then(|g| *g);
            pipeline = D3DVideoPipeline::new(
                device.clone(),
                ctx.clone(),
                src_w,
                src_h,
                cmd.max_width,
                cur_viewport,
                req_fps,
                bitrate,
                &cmd.codec,
            )?;
            frame_interval = Duration::from_secs_f64(1.0 / pipeline.fps as f64);
            ctrl.force_keyframe.store(true, Ordering::SeqCst);
        }

        let Some(tex) = next_tex else {
            let elapsed = tick_start.elapsed();
            if elapsed < frame_interval {
                thread::sleep(frame_interval - elapsed);
            }
            continue;
        };

        let force_kf = ctrl.force_keyframe.swap(false, Ordering::SeqCst);
        if force_kf {
            pipeline.force_keyframe();
        }
        let next_bps = ctrl.desired_bitrate.swap(0, Ordering::SeqCst);
        if next_bps > 0 {
            pipeline.set_bitrate(next_bps);
        }

        // Pre-encode frame-rate adaptation: keep P-chain intact by skipping before MFT.
        let skip_mod = ctrl.skip_mod.load(Ordering::Relaxed).max(1) as u64;
        frame_counter += 1;
        if !force_kf && skip_mod > 1 && (frame_counter % skip_mod) != 0 {
            continue;
        }

        if let Some(encoded) = pipeline.encode_bgra_texture(&tex)? {
            let region = cur_viewport
                .map(|v| v.region)
                .unwrap_or_else(Region::default);
            let pkt = FramePacket {
                data: encoded.au.data,
                width: encoded.width,
                height: encoded.height,
                keyframe: encoded.au.keyframe,
                hevc: encoded.hevc,
                source_aspect: (src_w as f32) / (src_h.max(1) as f32),
                region,
            };
            write_wincast_frame(&mut writer, &pkt)?;
            writer.flush()?;
        }

        let elapsed = tick_start.elapsed();
        if elapsed < frame_interval {
            thread::sleep(frame_interval - elapsed);
        }
    }
    Ok(())
}
