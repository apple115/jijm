mod shm;

use anyhow::{anyhow, Context, Result};
use ironrdp_connector::connection_activation::ConnectionActivationState;
use ironrdp_connector::{
    AudioPlaybackMode, BitmapConfig, ClientConnector, Config, Credentials, DesktopSize,
};
use ironrdp_displaycontrol::client::DisplayControlClient;
use ironrdp_displaycontrol::pdu::{DisplayControlMonitorLayout, DisplayControlPdu};
use ironrdp_dvc::{DrdynvcClient, DvcMessage};
use ironrdp_egfx::client::{GraphicsPipelineClient, GraphicsPipelineHandler};
use ironrdp_egfx::pdu::{
    CapabilitiesV103Flags, CapabilitiesV104Flags, CapabilitiesV107Flags, CapabilitiesV10Flags,
    CapabilitiesV8Flags, CapabilitySet,
};
use ironrdp_graphics::image_processing::PixelFormat;
use ironrdp_input::{Database, MouseButton, MousePosition, Operation, Scancode, WheelRotations};
use ironrdp_pdu::geometry::Rectangle as _;
use ironrdp_pdu::input::fast_path::FastPathInputEvent;
use ironrdp_pdu::rdp::capability_sets::BitmapCodecs;
use ironrdp_pdu::rdp::client_info::PerformanceFlags;
use ironrdp_pdu::WriteBuf;
use ironrdp_session::image::DecodedImage;
use ironrdp_session::{ActiveStage, ActiveStageBuilder, ActiveStageOutput};
use ironrdp_tokio::{
    split_tokio_framed, unsplit_tokio_framed, FramedWrite, TokioFramed,
};
use rustls::client::danger::{HandshakeSignatureValid, ServerCertVerified, ServerCertVerifier};
use rustls::pki_types::{CertificateDer, ServerName, UnixTime};
use rustls::{DigitallySignedStruct, SignatureScheme};
use serde::{Deserialize, Serialize};
use sha2::{Digest, Sha256};
use shm::ShmWriter;
use std::io::{self, Write};
use std::sync::{Arc, Mutex};
use tokio::io::{AsyncBufReadExt, BufReader};
use tokio::net::TcpStream;
use tokio::sync::mpsc;
use x509_cert::der::Decode as _;

#[derive(Debug, Deserialize)]
#[serde(tag = "t")]
enum Command {
    #[serde(rename = "connect")]
    Connect {
        host: String,
        port: u16,
        #[serde(default)]
        user: String,
        #[serde(default)]
        domain: String,
        #[serde(default)]
        password: String,
        #[serde(default = "default_w")]
        width: u16,
        #[serde(default = "default_h")]
        height: u16,
        #[serde(default = "default_scale")]
        scale: f64,
        shm_path: String,
        #[serde(default)]
        trusted_cert_fp: String,
    },
    #[serde(rename = "pointer")]
    Pointer {
        x: u16,
        y: u16,
        #[serde(default)]
        buttons: u8,
    },
    #[serde(rename = "wheel")]
    Wheel {
        #[serde(default)]
        dx: i16,
        #[serde(default)]
        dy: i16,
    },
    #[serde(rename = "key")]
    Key {
        scancode: u16,
        #[serde(default)]
        extended: bool,
        down: bool,
    },
    #[serde(rename = "unicode")]
    Unicode { char: String },
    #[serde(rename = "cad")]
    CAD {},
    #[serde(rename = "resize")]
    Resize {
        width: u16,
        height: u16,
        #[serde(default = "default_scale")]
        scale: f64,
    },
    #[serde(rename = "clipboard")]
    Clipboard {
        #[allow(dead_code)]
        text: String,
    },
    #[serde(rename = "disconnect")]
    Disconnect {},
}

fn default_w() -> u16 {
    1440
}
fn default_h() -> u16 {
    900
}
fn default_scale() -> f64 {
    1.0
}

#[derive(Debug, Serialize)]
#[serde(tag = "t")]
enum Event {
    #[serde(rename = "state")]
    State {
        state: &'static str,
        #[serde(skip_serializing_if = "Option::is_none")]
        message: Option<String>,
    },
    #[serde(rename = "frame")]
    Frame {
        seq: u64,
        w: u32,
        h: u32,
        dx: u32,
        dy: u32,
        dw: u32,
        dh: u32,
    },
    #[serde(rename = "cert")]
    Cert {
        fingerprint: String,
        subject: String,
        mismatch: bool,
        #[serde(skip_serializing_if = "Option::is_none")]
        previous_fp: Option<String>,
    },
    #[serde(rename = "error")]
    Error { message: String },
}

fn emit(ev: &Event) {
    if let Ok(line) = serde_json::to_string(ev) {
        let mut out = io::stdout().lock();
        let _ = writeln!(out, "{line}");
        let _ = out.flush();
    }
}

#[derive(Debug)]
struct FingerprintVerifier {
    captured: Arc<Mutex<Option<String>>>,
}

impl ServerCertVerifier for FingerprintVerifier {
    fn verify_server_cert(
        &self,
        end_entity: &CertificateDer<'_>,
        _intermediates: &[CertificateDer<'_>],
        _server_name: &ServerName<'_>,
        _ocsp_response: &[u8],
        _now: UnixTime,
    ) -> std::result::Result<ServerCertVerified, rustls::Error> {
        let digest = Sha256::digest(end_entity.as_ref());
        let fp = digest
            .iter()
            .map(|b| format!("{b:02x}"))
            .collect::<Vec<_>>()
            .join(":");
        if let Ok(mut guard) = self.captured.lock() {
            *guard = Some(fp);
        }
        Ok(ServerCertVerified::assertion())
    }

    fn verify_tls12_signature(
        &self,
        _message: &[u8],
        _cert: &CertificateDer<'_>,
        _dss: &DigitallySignedStruct,
    ) -> std::result::Result<HandshakeSignatureValid, rustls::Error> {
        Ok(HandshakeSignatureValid::assertion())
    }

    fn verify_tls13_signature(
        &self,
        _message: &[u8],
        _cert: &CertificateDer<'_>,
        _dss: &DigitallySignedStruct,
    ) -> std::result::Result<HandshakeSignatureValid, rustls::Error> {
        Ok(HandshakeSignatureValid::assertion())
    }

    fn supported_verify_schemes(&self) -> Vec<SignatureScheme> {
        #[allow(deprecated)]
        rustls::crypto::ring::default_provider()
            .signature_verification_algorithms
            .supported_schemes()
    }
}

fn extract_tls_server_public_key(cert_der: &[u8]) -> Result<Vec<u8>> {
    let cert = x509_cert::Certificate::from_der(cert_der)
        .map_err(|e| anyhow!("解析 X.509 证书失败: {e}"))?;
    Ok(cert
        .tbs_certificate
        .subject_public_key_info
        .subject_public_key
        .raw_bytes()
        .to_vec())
}

#[tokio::main]
async fn main() {
    #[allow(deprecated)]
    let _ = rustls::crypto::ring::default_provider().install_default();

    let (tx, mut rx) = mpsc::channel::<Command>(256);

    // Read NDJSON commands from stdin; EOF exits cleanly to prevent orphans.
    tokio::spawn(async move {
        let stdin = tokio::io::stdin();
        let mut lines = BufReader::new(stdin).lines();
        while let Ok(Some(line)) = lines.next_line().await {
            let trimmed = line.trim();
            if trimmed.is_empty() {
                continue;
            }
            match serde_json::from_str::<Command>(trimmed) {
                Ok(cmd) => {
                    let is_disconnect = matches!(cmd, Command::Disconnect {});
                    if tx.send(cmd).await.is_err() || is_disconnect {
                        break;
                    }
                }
                Err(err) => {
                    // Never log the raw line (it can carry the connect password).
                    eprintln!("jijm-rdp: ignored invalid command: {err}");
                }
            }
        }
    });

    let Some(first) = rx.recv().await else {
        return;
    };
    let Command::Connect {
        host,
        port,
        user,
        domain,
        password,
        width,
        height,
        scale,
        shm_path,
        trusted_cert_fp,
    } = first
    else {
        emit(&Event::Error {
            message: "expected connect command first".into(),
        });
        return;
    };

    if let Err(err) = run_session(
        host,
        port,
        user,
        domain,
        password,
        width,
        height,
        scale,
        shm_path,
        trusted_cert_fp,
        rx,
    )
    .await
    {
        emit(&Event::Error {
            message: format!("{err:#}"),
        });
    }
}

fn clamp_even(v: u16, min_v: u16, max_v: u16) -> u16 {
    let clamped = v.clamp(min_v, max_v);
    (clamped & !1).max(min_v)
}

fn desktop_and_device_scale(scale: f64) -> (u32, u32) {
    let desktop = ((scale.clamp(1.0, 2.0) * 100.0).round() as u32).clamp(100, 200);
    let device = if desktop >= 175 {
        180
    } else if desktop >= 125 {
        140
    } else {
        100
    };
    (desktop, device)
}

fn physical_size_mm(width: u32, height: u32, scale: f64) -> (u32, u32) {
    // Derive realistic display dimensions in mm (MS-RDPBCGR / MS-RDPEDISP valid range: 10..=10000)
    // so Windows Server honours desktopScaleFactor instead of ignoring HiDPI when physical size is 0.
    let dpi = 96.0 * scale.clamp(1.0, 3.0);
    let w_mm = ((f64::from(width) / dpi) * 25.4).round() as u32;
    let h_mm = ((f64::from(height) / dpi) * 25.4).round() as u32;
    (w_mm.clamp(10, 10_000), h_mm.clamp(10, 10_000))
}

struct EgfxHandler;

impl GraphicsPipelineHandler for EgfxHandler {
    fn capabilities(&self) -> Vec<CapabilitySet> {
        // Advertise modern MS-RDPEGFX V10.7..V10 with AVC_DISABLED and full 100 MB cache
        // (no SMALL_CACHE). Without H.264/AVC420 chroma subsampling, Windows uses ClearCodec
        // (lossless text/UI) + RFX Progressive (lossless final refinement) + uncompressed 32bpp.
        vec![
            CapabilitySet::V10_7 {
                flags: CapabilitiesV107Flags::AVC_DISABLED,
            },
            CapabilitySet::V10_6 {
                flags: CapabilitiesV104Flags::AVC_DISABLED,
            },
            CapabilitySet::V10_5 {
                flags: CapabilitiesV104Flags::AVC_DISABLED,
            },
            CapabilitySet::V10_4 {
                flags: CapabilitiesV104Flags::AVC_DISABLED,
            },
            CapabilitySet::V10_3 {
                flags: CapabilitiesV103Flags::AVC_DISABLED,
            },
            CapabilitySet::V10_2 {
                flags: CapabilitiesV10Flags::AVC_DISABLED,
            },
            CapabilitySet::V10 {
                flags: CapabilitiesV10Flags::AVC_DISABLED,
            },
            CapabilitySet::V8 {
                flags: CapabilitiesV8Flags::empty(),
            },
        ]
    }
}

#[allow(clippy::too_many_arguments, deprecated)]
async fn run_session(
    host: String,
    port: u16,
    user: String,
    domain: String,
    password: String,
    width: u16,
    height: u16,
    scale: f64,
    shm_path: String,
    trusted_cert_fp: String,
    mut rx: mpsc::Receiver<Command>,
) -> Result<()> {
    emit(&Event::State {
        state: "connecting",
        message: None,
    });

    let mut shm = ShmWriter::open(&shm_path)?;
    let addr = format!("{host}:{port}");
    let tcp = TcpStream::connect(&addr)
        .await
        .with_context(|| format!("无法连接 {addr}"))?;
    let _ = tcp.set_nodelay(true);
    let client_addr = tcp.local_addr().context("local_addr")?;

    let mut framed = TokioFramed::new(tcp);

    let init_w = clamp_even(width, 640, 3840);
    let init_h = clamp_even(height, 480, 2160);
    let (scale_factor, device_sf) = desktop_and_device_scale(scale);
    let init_phys = physical_size_mm(u32::from(init_w), u32::from(init_h), scale);
    let config = Config {
        credentials: Credentials::UsernamePassword {
            username: user,
            password,
        },
        domain: if domain.is_empty() {
            None
        } else {
            Some(domain)
        },
        enable_tls: true,
        enable_credssp: true,
        enable_standard_rdp_security: false,
        keyboard_type: ironrdp_pdu::gcc::KeyboardType::IBM_ENHANCED,
        keyboard_subtype: 0,
        keyboard_functional_keys_count: 12,
        keyboard_layout: 0x0409,
        connection_type: ironrdp_pdu::gcc::ConnectionType::Lan,
        ime_file_name: String::new(),
        dig_product_id: String::new(),
        desktop_size: DesktopSize {
            width: init_w,
            height: init_h,
        },
        monitor_layout: None,
        desktop_scale_factor: scale_factor,
        desktop_physical_size: Some(init_phys),
        desktop_orientation: None,
        device_scale_factor: Some(device_sf),
        monitor_extended_layout: None,
        relative_mouse_input: false,
        // Never advertise legacy RDP 7.1 RemoteFX (always lossy DWT wavelets).
        // Primary rendering uses MS-RDPEGFX (ClearCodec + lossless RFX Progressive);
        // non-EGFX fallback stays lossless 32bpp RLE/RDP6.
        bitmap: Some(BitmapConfig {
            lossy_compression: false,
            color_depth: 32,
            codecs: BitmapCodecs(Vec::new()),
            drawing_orders: false,
        }),
        client_build: 0,
        client_name: "jijm".into(),
        client_dir: "C:\\Windows\\System32\\mstscax.dll".into(),
        alternate_shell: String::new(),
        work_dir: String::new(),
        remote_application_mode: false,
        rail_support_level: ironrdp_pdu::rdp::capability_sets::RailSupportLevel::empty(),
        platform: ironrdp_pdu::rdp::capability_sets::MajorPlatformType::MACINTOSH,
        hardware_id: None,
        request_data: None,
        autologon: true,
        enable_audio_playback: false,
        enable_audio_capture: false,
        redirect_multiple_audio_devices: false,
        audio_playback_mode: Some(AudioPlaybackMode::Disabled),
        performance_flags: PerformanceFlags::ENABLE_FONT_SMOOTHING
            | PerformanceFlags::ENABLE_DESKTOP_COMPOSITION,
        license_cache: None,
        timezone_info: Default::default(),
        dynamic_time_zone: None,
        compression_type: None,
        enable_server_pointer: false,
        pointer_software_rendering: true,
        multitransport_flags: None,
        support_dyn_vc_gfx_protocol: true,
        rdp_version: ironrdp_pdu::gcc::RdpVersion::V10_12,
    };

    let display_control = DisplayControlClient::new(move |caps| {
        let Ok(layout) = DisplayControlMonitorLayout::new_single_primary_monitor(
            u32::from(init_w),
            u32::from(init_h),
            Some(scale_factor),
            Some(init_phys),
        ) else {
            return Ok(Vec::new());
        };
        let layout = layout.fit_to_capabilities(&caps).unwrap_or(layout);
        Ok(vec![Box::new(DisplayControlPdu::from(layout)) as DvcMessage])
    });

    let mut connector = ClientConnector::new(config, client_addr).with_static_channel(
        DrdynvcClient::new()
            .with_dynamic_channel(GraphicsPipelineClient::new(Box::new(EgfxHandler), None))
            .with_dynamic_channel(display_control),
    );

    let should_upgrade = ironrdp_tokio::connect_begin(&mut framed, &mut connector)
        .await
        .context("RDP 握手初始化失败")?;

    let initial_stream = framed.into_inner_no_leftover();
    let captured_fp = Arc::new(Mutex::new(None));
    let verifier = Arc::new(FingerprintVerifier {
        captured: Arc::clone(&captured_fp),
    });
    let provider = Arc::new(rustls::crypto::ring::default_provider());
    let tls_cfg = rustls::ClientConfig::builder_with_provider(provider)
        .with_safe_default_protocol_versions()
        .context("TLS 协议配置失败")?
        .dangerous()
        .with_custom_certificate_verifier(verifier)
        .with_no_client_auth();
    let connector_tls = tokio_rustls::TlsConnector::from(Arc::new(tls_cfg));
    let server_name = ServerName::try_from(host.clone())
        .unwrap_or_else(|_| ServerName::try_from("localhost".to_string()).unwrap());

    let tls_stream = connector_tls
        .connect(server_name, initial_stream)
        .await
        .context("RDP TLS 握手失败")?;

    let peer_fp = captured_fp
        .lock()
        .ok()
        .and_then(|g| g.clone())
        .unwrap_or_default();

    let expected_fp = trusted_cert_fp.trim().to_ascii_lowercase();
    if !peer_fp.is_empty() && peer_fp != expected_fp {
        emit(&Event::Cert {
            fingerprint: peer_fp,
            subject: host.clone(),
            mismatch: !expected_fp.is_empty(),
            previous_fp: if expected_fp.is_empty() {
                None
            } else {
                Some(expected_fp)
            },
        });
        return Ok(());
    }

    let pub_key = {
        let (_, conn) = tls_stream.get_ref();
        let certs = conn
            .peer_certificates()
            .ok_or_else(|| anyhow!("服务器未提供 TLS 证书"))?;
        let leaf = certs.first().ok_or_else(|| anyhow!("空证书链"))?;
        extract_tls_server_public_key(leaf.as_ref()).context("解析服务器证书公钥失败")?
    };

    let mut tls_framed = TokioFramed::new(tls_stream);
    let upgraded = ironrdp_tokio::mark_as_upgraded(should_upgrade, &mut connector);

    let mut network_client = ironrdp_tokio::reqwest::ReqwestNetworkClient::new();
    let outcome = ironrdp_tokio::connect_finalize(
        upgraded,
        connector,
        &mut tls_framed,
        &mut network_client,
        host.clone().into(),
        pub_key,
        None,
    )
    .await
    .context("RDP 认证或会话建立失败")?;
    let connection_result = outcome.into_connected().context("RDP 会话被重定向")?;

    let activation_factory = connection_result.activation_factory;
    let mut image = DecodedImage::new(
        PixelFormat::RgbA32,
        connection_result.desktop_size.width,
        connection_result.desktop_size.height,
    );
    let mut active_stage = ActiveStageBuilder {
        static_channels: connection_result.static_channels,
        user_channel_id: connection_result.user_channel_id,
        io_channel_id: connection_result.io_channel_id,
        message_channel_id: connection_result.message_channel_id,
        share_id: connection_result.share_id,
        compression_type: connection_result.compression_type,
        enable_server_pointer: connection_result.enable_server_pointer,
        pointer_software_rendering: connection_result.pointer_software_rendering,
    }
    .build();
    let (mut reader, mut writer) = split_tokio_framed(tls_framed);

    emit(&Event::State {
        state: "connected",
        message: None,
    });

    let mut input_db = Database::new();
    let mut last_buttons: u8 = 0;

    loop {
        let mut need_reactivate = false;
        tokio::select! {
            pdu = reader.read_pdu() => {
                let (action, payload) = pdu.context("读取 RDP 数据失败")?;
                let outputs = active_stage.process(&mut image, action, &payload, None).context("处理 RDP 帧失败")?;
                for out in outputs {
                    match out {
                        ActiveStageOutput::ResponseFrame(frame) => {
                            writer.write_all(&frame).await.context("写入 RDP 响应失败")?;
                        }
                        ActiveStageOutput::GraphicsUpdate(region) => {
                            let w = u32::from(image.width());
                            let h = u32::from(image.height());
                            let dx = u32::from(region.left);
                            let dy = u32::from(region.top);
                            let dw = u32::from(region.width());
                            let dh = u32::from(region.height());
                            if let Ok(seq) = shm.write_rgba_dirty(image.data(), w, h, dx, dy, dw, dh) {
                                emit(&Event::Frame { seq, w, h, dx, dy, dw, dh });
                            }
                        }
                        ActiveStageOutput::DeactivateAll => {
                            need_reactivate = true;
                            break;
                        }
                        ActiveStageOutput::Terminate(_) => {
                            emit(&Event::State { state: "disconnected", message: None });
                            return Ok(());
                        }
                        _ => {}
                    }
                }
            }
            maybe_cmd = rx.recv() => {
                let Some(cmd) = maybe_cmd else {
                    break;
                };
                match cmd {
                    Command::Disconnect {} => {
                        let _ = active_stage.graceful_shutdown();
                        emit(&Event::State { state: "disconnected", message: None });
                        return Ok(());
                    }
                    Command::Pointer { x, y, buttons } => {
                        let mut ops = vec![Operation::MouseMove(MousePosition { x, y })];
                        let changes = [
                            (1u8, MouseButton::Left),
                            (2u8, MouseButton::Right),
                            (4u8, MouseButton::Middle),
                        ];
                        for (bit, btn) in changes {
                            let was = (last_buttons & bit) != 0;
                            let now = (buttons & bit) != 0;
                            if now && !was {
                                ops.push(Operation::MouseButtonPressed(btn));
                            } else if !now && was {
                                ops.push(Operation::MouseButtonReleased(btn));
                            }
                        }
                        last_buttons = buttons;
                        let events = input_db.apply(ops);
                        send_fastpath_events(&mut active_stage, &mut image, &mut writer, &events).await?;
                    }
                    Command::Wheel { dx, dy } => {
                        let mut ops = Vec::new();
                        if dy != 0 {
                            ops.push(Operation::WheelRotations(WheelRotations {
                                is_vertical: true,
                                rotation_units: dy,
                            }));
                        }
                        if dx != 0 {
                            ops.push(Operation::WheelRotations(WheelRotations {
                                is_vertical: false,
                                rotation_units: dx,
                            }));
                        }
                        let events = input_db.apply(ops);
                        send_fastpath_events(&mut active_stage, &mut image, &mut writer, &events).await?;
                    }
                    Command::Key { scancode, extended, down } => {
                        let sc = Scancode::from_u8(extended, scancode as u8);
                        let op = if down {
                            Operation::KeyPressed(sc)
                        } else {
                            Operation::KeyReleased(sc)
                        };
                        let events = input_db.apply([op]);
                        send_fastpath_events(&mut active_stage, &mut image, &mut writer, &events).await?;
                    }
                    Command::Unicode { char: s } => {
                        let mut ops = Vec::new();
                        for ch in s.chars() {
                            ops.push(Operation::UnicodeKeyPressed(ch));
                            ops.push(Operation::UnicodeKeyReleased(ch));
                        }
                        let events = input_db.apply(ops);
                        send_fastpath_events(&mut active_stage, &mut image, &mut writer, &events).await?;
                    }
                    Command::CAD {} => {
                        let ctrl = Scancode::from_u8(false, 0x1D);
                        let alt = Scancode::from_u8(false, 0x38);
                        let del = Scancode::from_u8(true, 0x53);
                        let events = input_db.apply([
                            Operation::KeyPressed(ctrl),
                            Operation::KeyPressed(alt),
                            Operation::KeyPressed(del),
                            Operation::KeyReleased(del),
                            Operation::KeyReleased(alt),
                            Operation::KeyReleased(ctrl),
                        ]);
                        send_fastpath_events(&mut active_stage, &mut image, &mut writer, &events).await?;
                    }
                    Command::Resize { width, height, scale } => {
                        let w = u32::from(clamp_even(width, 640, 3840));
                        let h = u32::from(clamp_even(height, 480, 2160));
                        let (sf, _) = desktop_and_device_scale(scale);
                        let phys = physical_size_mm(w, h, scale);
                        let pdus = active_stage
                            .get_svc_processor::<DrdynvcClient>()
                            .and_then(|dvc| {
                                let ch = dvc.get_dvc::<DisplayControlClient>()?;
                                ch.processor()
                                    .encode_single_primary_monitor(ch.channel_id(), w, h, Some(sf), Some(phys))
                                    .ok()
                            });
                        if let Some(pdus) = pdus {
                            if let Ok(frame) =
                                active_stage.process_svc_messages_by_name(&DrdynvcClient::NAME, pdus)
                            {
                                let _ = writer.write_all(&frame).await;
                            }
                        }
                    }
                    Command::Clipboard { .. } | Command::Connect { .. } => {}
                }
            }
        }

        if need_reactivate {
            let mut framed = unsplit_tokio_framed(reader, writer);
            let mut activation = activation_factory.create();
            let mut buf = WriteBuf::new();
            loop {
                ironrdp_tokio::single_sequence_step(&mut framed, &mut activation, &mut buf)
                    .await
                    .context("RDP 重新激活失败")?;
                match activation.connection_activation_state() {
                    ConnectionActivationState::Finalized {
                        desktop_size,
                        share_id,
                        static_channel_chunk_size,
                        enable_server_pointer,
                        pointer_software_rendering,
                        ..
                    } => {
                        active_stage.reactivate(
                            activation_factory.io_channel_id(),
                            activation_factory.user_channel_id(),
                            share_id,
                            enable_server_pointer,
                            pointer_software_rendering,
                            static_channel_chunk_size,
                        );
                        if image.width() != desktop_size.width || image.height() != desktop_size.height {
                            image = DecodedImage::new(
                                PixelFormat::RgbA32,
                                desktop_size.width,
                                desktop_size.height,
                            );
                        }
                        break;
                    }
                    ConnectionActivationState::Redirected { .. } => {
                        emit(&Event::State { state: "disconnected", message: None });
                        return Ok(());
                    }
                    _ => {}
                }
            }
            let (new_reader, new_writer) = split_tokio_framed(framed);
            reader = new_reader;
            writer = new_writer;
        }
    }
    Ok(())
}

async fn send_fastpath_events<W: FramedWrite>(
    stage: &mut ActiveStage,
    image: &mut DecodedImage,
    writer: &mut W,
    events: &[FastPathInputEvent],
) -> Result<()> {
    if events.is_empty() {
        return Ok(());
    }
    let outputs = stage.process_fastpath_input(image, events)?;
    for out in outputs {
        if let ActiveStageOutput::ResponseFrame(frame) = out {
            writer.write_all(&frame).await?;
        }
    }
    Ok(())
}

#[cfg(test)]
mod tests {
    use super::*;
    use ironrdp_input::{Database, Operation, Scancode};
    use ironrdp_pdu::input::fast_path::KeyboardFlags;

    fn keyboard_events(events: &[FastPathInputEvent]) -> Vec<(bool, bool, u8)> {
        events
            .iter()
            .filter_map(|e| match e {
                FastPathInputEvent::KeyboardEvent(flags, code) => Some((
                    flags.contains(KeyboardFlags::RELEASE),
                    flags.contains(KeyboardFlags::EXTENDED),
                    *code,
                )),
                _ => None,
            })
            .collect()
    }

    #[test]
    fn parses_go_key_and_pointer_wire_commands() {
        // The Go sidecar client always includes x/y and always includes down,
        // even when false; serde must accept the extra fields and keep down=false.
        let up: Command = serde_json::from_str(
            r#"{"t":"key","x":0,"y":0,"scancode":30,"down":false}"#,
        )
        .unwrap();
        match up {
            Command::Key { scancode, extended, down } => {
                assert_eq!(scancode, 30);
                assert!(!extended);
                assert!(!down);
            }
            other => panic!("unexpected command: {other:?}"),
        }
        let down: Command = serde_json::from_str(
            r#"{"t":"key","x":0,"y":0,"scancode":72,"extended":true,"down":true}"#,
        )
        .unwrap();
        match down {
            Command::Key { scancode, extended, down } => {
                assert_eq!(scancode, 72);
                assert!(extended);
                assert!(down);
            }
            other => panic!("unexpected command: {other:?}"),
        }
        let ptr: Command = serde_json::from_str(r#"{"t":"pointer","x":0,"y":0}"#).unwrap();
        match ptr {
            Command::Pointer { x, y, buttons } => {
                assert_eq!((x, y, buttons), (0, 0, 0));
            }
            other => panic!("unexpected command: {other:?}"),
        }
        // A missing down field must be rejected so the Go side cannot silently
        // regress to omitting key-up again.
        assert!(serde_json::from_str::<Command>(r#"{"t":"key","scancode":30}"#).is_err());
    }

    #[test]
    fn database_emits_matching_down_and_up_events() {
        let mut db = Database::new();
        let a = Scancode::from_u8(false, 0x1E);
        let down = db.apply([Operation::KeyPressed(a)]);
        assert_eq!(keyboard_events(&down), vec![(false, false, 0x1E)]);
        let up = db.apply([Operation::KeyReleased(a)]);
        assert_eq!(keyboard_events(&up), vec![(true, false, 0x1E)]);
        // Releasing a key that is already up emits nothing.
        let again = db.apply([Operation::KeyReleased(a)]);
        assert!(keyboard_events(&again).is_empty());
    }

    #[test]
    fn database_emits_shift_ctrl_and_extended_arrow_chords() {
        let mut db = Database::new();
        let shift = Scancode::from_u8(false, 0x2A);
        let ctrl = Scancode::from_u8(false, 0x1D);
        let a = Scancode::from_u8(false, 0x1E);
        let events = db.apply([
            Operation::KeyPressed(ctrl),
            Operation::KeyPressed(a),
            Operation::KeyReleased(a),
            Operation::KeyReleased(ctrl),
        ]);
        assert_eq!(
            keyboard_events(&events),
            vec![
                (false, false, 0x1D),
                (false, false, 0x1E),
                (true, false, 0x1E),
                (true, false, 0x1D),
            ]
        );
        let up_arrow = Scancode::from_u8(true, 0x48);
        let events = db.apply([
            Operation::KeyPressed(shift),
            Operation::KeyPressed(up_arrow),
            Operation::KeyReleased(up_arrow),
            Operation::KeyReleased(shift),
        ]);
        assert_eq!(
            keyboard_events(&events),
            vec![
                (false, false, 0x2A),
                (false, true, 0x48),
                (true, true, 0x48),
                (true, false, 0x2A),
            ]
        );
    }

    #[test]
    fn database_repeat_press_never_sticks_key() {
        let mut db = Database::new();
        let k = Scancode::from_u8(false, 0x1E);
        let _ = db.apply([Operation::KeyPressed(k)]);
        let repeat = db.apply([Operation::KeyPressed(k)]);
        assert_eq!(
            keyboard_events(&repeat),
            vec![(true, false, 0x1E), (false, false, 0x1E)]
        );
        let up = db.apply([Operation::KeyReleased(k)]);
        assert_eq!(keyboard_events(&up), vec![(true, false, 0x1E)]);
        assert!(!db.is_key_pressed(k));
    }
}
