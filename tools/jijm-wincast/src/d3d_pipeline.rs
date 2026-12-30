#![cfg(windows)]

use crate::annexb::{AvccAccessUnit, AvccConverter, VideoCodec};
use crate::proto::{compute_crop_and_scale, CropAndScale, ProbeResult, Viewport};
use crate::vdd::detect_vdd;
use anyhow::{anyhow, bail, Context, Result};
use std::ptr;
use windows::core::{Interface, GUID, VARIANT};
use windows::Win32::Foundation::{HANDLE, RECT};
use windows::Win32::Graphics::Direct3D::{
    D3D_DRIVER_TYPE_HARDWARE, D3D_DRIVER_TYPE_UNKNOWN, D3D_FEATURE_LEVEL_11_0,
};
use windows::Win32::Graphics::Direct3D11::{
    D3D11CreateDevice, ID3D11Device, ID3D11DeviceContext, ID3D11Multithread, ID3D11Texture2D,
    ID3D11VideoContext, ID3D11VideoDevice, ID3D11VideoProcessor, ID3D11VideoProcessorEnumerator,
    ID3D11VideoProcessorInputView, ID3D11VideoProcessorOutputView, D3D11_BIND_RENDER_TARGET,
    D3D11_CPU_ACCESS_READ, D3D11_CREATE_DEVICE_BGRA_SUPPORT, D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
    D3D11_MAPPED_SUBRESOURCE, D3D11_MAP_READ, D3D11_SDK_VERSION, D3D11_TEX2D_VPIV,
    D3D11_TEX2D_VPOV, D3D11_TEXTURE2D_DESC, D3D11_USAGE_DEFAULT, D3D11_USAGE_STAGING,
    D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE, D3D11_VIDEO_PROCESSOR_COLOR_SPACE,
    D3D11_VIDEO_PROCESSOR_CONTENT_DESC, D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC,
    D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC_0, D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC,
    D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC_0, D3D11_VIDEO_PROCESSOR_STREAM,
    D3D11_VIDEO_USAGE_OPTIMAL_SPEED, D3D11_VPIV_DIMENSION_TEXTURE2D,
    D3D11_VPOV_DIMENSION_TEXTURE2D,
};
use windows::Win32::Graphics::Dxgi::Common::{DXGI_FORMAT_NV12, DXGI_SAMPLE_DESC};
use windows::Win32::Graphics::Dxgi::IDXGIAdapter1;
use windows::Win32::Media::MediaFoundation::{
    eAVEncCommonRateControlMode_CBR, eAVEncH264VProfile_High, ICodecAPI, IMFActivate,
    IMFDXGIDeviceManager, IMFMediaBuffer, IMFMediaEventGenerator, IMFMediaType, IMFSample,
    IMFTransform, MFCreateDXGIDeviceManager, MFCreateDXGISurfaceBuffer, MFCreateMediaType,
    MFCreateMemoryBuffer, MFCreateSample, MFStartup, MFTEnumEx, METransformHaveOutput,
    METransformNeedInput, MFMediaType_Video, MFNominalRange_0_255, MFSampleExtension_CleanPoint,
    MFSTARTUP_FULL, MFVideoFormat_H264, MFVideoFormat_HEVC, MFVideoFormat_NV12,
    MFVideoInterlace_Progressive, MFVideoTransferMatrix_BT709, MFT_CATEGORY_VIDEO_ENCODER,
    MFT_ENUM_FLAG_ASYNCMFT, MFT_ENUM_FLAG_HARDWARE, MFT_ENUM_FLAG_SORTANDFILTER,
    MFT_ENUM_FLAG_SYNCMFT, MFT_FRIENDLY_NAME_Attribute, MFT_MESSAGE_COMMAND_FLUSH,
    MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, MFT_MESSAGE_NOTIFY_END_OF_STREAM,
    MEDIA_EVENT_GENERATOR_GET_EVENT_FLAGS,
    MFT_MESSAGE_NOTIFY_START_OF_STREAM, MFT_MESSAGE_SET_D3D_MANAGER, MFT_OUTPUT_DATA_BUFFER,
    MFT_OUTPUT_STREAM_PROVIDES_SAMPLES, MFT_REGISTER_TYPE_INFO, MF_E_NO_EVENTS_AVAILABLE,
    MF_E_TRANSFORM_NEED_MORE_INPUT, MF_E_TRANSFORM_STREAM_CHANGE, MF_EVENT_FLAG_NO_WAIT,
    MF_MT_AVG_BITRATE, MF_MT_FRAME_RATE, MF_MT_FRAME_SIZE, MF_MT_INTERLACE_MODE, MF_MT_MAJOR_TYPE,
    MF_MT_MPEG2_PROFILE, MF_MT_PIXEL_ASPECT_RATIO, MF_MT_SUBTYPE, MF_MT_VIDEO_NOMINAL_RANGE,
    MF_MT_YUV_MATRIX, MF_TRANSFORM_ASYNC, MF_TRANSFORM_ASYNC_UNLOCK, MF_VERSION,
    CODECAPI_AVEncCommonBufferSize, CODECAPI_AVEncCommonMeanBitRate,
    CODECAPI_AVEncCommonRateControlMode, CODECAPI_AVEncMPVDefaultBPictureCount,
    CODECAPI_AVEncMPVGOPSize, CODECAPI_AVEncVideoForceKeyFrame, CODECAPI_AVLowLatencyMode,
};
use windows::Win32::Security::{GetTokenInformation, TokenElevation, TOKEN_ELEVATION, TOKEN_QUERY};
use windows::Win32::System::Com::{CoInitializeEx, CoTaskMemFree, COINIT_MULTITHREADED};
use windows::Win32::System::Threading::{GetCurrentProcess, OpenProcessToken};

const NV12_RING_SIZE: usize = 3;

pub fn init_com_and_mf() -> Result<()> {
    unsafe {
        let _ = CoInitializeEx(None, COINIT_MULTITHREADED);
        MFStartup(MF_VERSION, MFSTARTUP_FULL).context("MFStartup")?;
    }
    Ok(())
}

pub fn is_process_elevated() -> bool {
    unsafe {
        let mut token = HANDLE::default();
        if OpenProcessToken(GetCurrentProcess(), TOKEN_QUERY, &mut token).is_err() {
            return false;
        }
        let mut elev = TOKEN_ELEVATION::default();
        let mut ret_len = 0u32;
        let ok = GetTokenInformation(
            token,
            TokenElevation,
            Some((&mut elev as *mut TOKEN_ELEVATION).cast()),
            std::mem::size_of::<TOKEN_ELEVATION>() as u32,
            &mut ret_len,
        )
        .is_ok();
        let _ = windows::Win32::Foundation::CloseHandle(token);
        ok && elev.TokenIsElevated != 0
    }
}

fn find_encoder_activate(subtype: GUID, hardware_only: bool) -> Option<(IMFActivate, String)> {
    let out_info = MFT_REGISTER_TYPE_INFO {
        guidMajorType: MFMediaType_Video,
        guidSubtype: subtype,
    };
    let flags = if hardware_only {
        MFT_ENUM_FLAG_HARDWARE | MFT_ENUM_FLAG_SORTANDFILTER
    } else {
        MFT_ENUM_FLAG_SYNCMFT | MFT_ENUM_FLAG_ASYNCMFT | MFT_ENUM_FLAG_SORTANDFILTER
    };

    let mut ptrs: *mut Option<IMFActivate> = ptr::null_mut();
    let mut count: u32 = 0;
    unsafe {
        if MFTEnumEx(
            MFT_CATEGORY_VIDEO_ENCODER,
            flags,
            None,
            Some(&out_info),
            &mut ptrs,
            &mut count,
        )
        .is_err()
            || count == 0
            || ptrs.is_null()
        {
            return None;
        }

        let slice = std::slice::from_raw_parts_mut(ptrs, count as usize);
        let mut picked: Option<(IMFActivate, String)> = None;
        for slot in slice.iter_mut() {
            if let Some(act) = slot.take() {
                if picked.is_none() {
                    let name = read_friendly_name(&act).unwrap_or_default();
                    picked = Some((act, name));
                }
            }
        }
        CoTaskMemFree(Some(ptrs.cast()));
        picked
    }
}

fn read_friendly_name(act: &IMFActivate) -> Option<String> {
    unsafe {
        let mut len = match act.GetStringLength(&MFT_FRIENDLY_NAME_Attribute) {
            Ok(len) if len > 0 => len,
            _ => return None,
        };
        let mut buf = vec![0u16; (len + 1) as usize];
        if act
            .GetString(&MFT_FRIENDLY_NAME_Attribute, &mut buf, Some(&mut len))
            .is_err()
        {
            return None;
        }
        let end = buf.iter().position(|&c| c == 0).unwrap_or(buf.len());
        Some(String::from_utf16_lossy(&buf[..end]))
    }
}

pub fn probe_hardware(dpi_aware: bool) -> ProbeResult {
    let _ = init_com_and_mf();
    let hw_hevc = find_encoder_activate(MFVideoFormat_HEVC, true);
    let hw_h264 = find_encoder_activate(MFVideoFormat_H264, true);
    let encoder_name = hw_hevc
        .as_ref()
        .map(|(_, n)| n.clone())
        .or_else(|| hw_h264.as_ref().map(|(_, n)| n.clone()))
        .unwrap_or_else(|| "Software Fallback".to_string());
    let vdd = detect_vdd();
    ProbeResult {
        hardware_h264: hw_h264.is_some(),
        hardware_hevc: hw_hevc.is_some(),
        encoder_name,
        has_vdd: vdd.is_some(),
        vdd_display_id: vdd.map(|v| v.display_id).unwrap_or(0),
        elevated: is_process_elevated(),
        dpi_aware,
    }
}

pub fn create_d3d11_device_for_adapter(
    adapter: Option<&IDXGIAdapter1>,
) -> Result<(ID3D11Device, ID3D11DeviceContext)> {
    let feature_levels = [D3D_FEATURE_LEVEL_11_0];
    let mut device: Option<ID3D11Device> = None;
    let mut ctx: Option<ID3D11DeviceContext> = None;
    let driver_type = if adapter.is_some() {
        D3D_DRIVER_TYPE_UNKNOWN
    } else {
        D3D_DRIVER_TYPE_HARDWARE
    };
    unsafe {
        let base_adapter = adapter.map(|a| a.cast().unwrap());
        D3D11CreateDevice(
            base_adapter.as_ref(),
            driver_type,
            None,
            D3D11_CREATE_DEVICE_BGRA_SUPPORT | D3D11_CREATE_DEVICE_VIDEO_SUPPORT,
            Some(&feature_levels),
            D3D11_SDK_VERSION,
            Some(&mut device),
            None,
            Some(&mut ctx),
        )
        .context("D3D11CreateDevice")?;
    }
    let device = device.ok_or_else(|| anyhow!("D3D11CreateDevice returned null device"))?;
    let ctx = ctx.ok_or_else(|| anyhow!("D3D11CreateDevice returned null context"))?;
    if let Ok(mt) = device.cast::<ID3D11Multithread>() {
        unsafe {
            let _ = mt.SetMultithreadProtected(true);
        }
    }
    Ok((device, ctx))
}

pub fn create_d3d11_device() -> Result<(ID3D11Device, ID3D11DeviceContext)> {
    create_d3d11_device_for_adapter(None)
}

fn pack_u64(hi: u32, lo: u32) -> u64 {
    ((hi as u64) << 32) | (lo as u64)
}

pub struct EncodedFrame {
    pub au: AvccAccessUnit,
    pub width: u32,
    pub height: u32,
    pub hevc: bool,
}

/// GPU zero-copy pipeline:
///   BGRA ID3D11Texture2D -> ID3D11VideoProcessor (1:1 Viewport Crop/Scale + BT.709 full-range BGRA->NV12)
///   -> 3-slot NV12 ring -> MFCreateDXGISurfaceBuffer (HW) or staging readback (SW)
///   -> Media Foundation Async/Sync MFT (HEVC preferred / H.264 High / SW 1080p@30 fallback)
///   -> AvccConverter (4-byte AVCC NALUs)
pub struct D3DVideoPipeline {
    device: ID3D11Device,
    ctx: ID3D11DeviceContext,
    video_device: ID3D11VideoDevice,
    video_ctx: ID3D11VideoContext,
    vp_enum: ID3D11VideoProcessorEnumerator,
    vp: ID3D11VideoProcessor,
    nv12_ring: Vec<(ID3D11Texture2D, ID3D11VideoProcessorOutputView)>,
    nv12_staging: Option<ID3D11Texture2D>,
    ring_idx: usize,
    _dxgi_mgr: IMFDXGIDeviceManager,
    mft: IMFTransform,
    async_events: Option<IMFMediaEventGenerator>,
    codec_api: Option<ICodecAPI>,
    converter: AvccConverter,
    mft_provides_samples: bool,
    output_buf_size: u32,
    crop: CropAndScale,
    pub fps: u32,
    frame_index: u64,
    pub hardware: bool,
    pub encoder_name: String,
}

impl D3DVideoPipeline {
    pub fn new(
        device: ID3D11Device,
        ctx: ID3D11DeviceContext,
        source_w: u32,
        source_h: u32,
        max_width: u32,
        viewport: Option<Viewport>,
        fps: u32,
        bitrate_bps: u32,
        requested_codec: &str,
    ) -> Result<Self> {
        init_com_and_mf()?;

        // Select encoder first so software fallback can enforce 1080p/30fps cap cleanly.
        let prefer_hevc = requested_codec.eq_ignore_ascii_case("hevc");
        let (activate, codec, hardware, encoder_name) = if prefer_hevc {
            if let Some((act, name)) = find_encoder_activate(MFVideoFormat_HEVC, true) {
                (act, VideoCodec::Hevc, true, name)
            } else if let Some((act, name)) = find_encoder_activate(MFVideoFormat_H264, true) {
                (act, VideoCodec::H264, true, name)
            } else if let Some((act, name)) = find_encoder_activate(MFVideoFormat_H264, false) {
                (act, VideoCodec::H264, false, name)
            } else {
                bail!("no Media Foundation H.264/HEVC encoder available");
            }
        } else if let Some((act, name)) = find_encoder_activate(MFVideoFormat_H264, true) {
            (act, VideoCodec::H264, true, name)
        } else if let Some((act, name)) = find_encoder_activate(MFVideoFormat_H264, false) {
            (act, VideoCodec::H264, false, name)
        } else {
            bail!("no Media Foundation H.264 encoder available");
        };

        let eff_max_width = if !hardware {
            if max_width == 0 { 1920 } else { max_width.min(1920) }
        } else {
            max_width
        };
        let mut crop = compute_crop_and_scale(source_w, source_h, eff_max_width, viewport);
        if !hardware && crop.out_h > 1080 {
            let scale = 1080.0 / crop.out_h as f64;
            crop.out_w = (((crop.out_w as f64 * scale) as u32) & !1).max(16);
            crop.out_h = 1080;
        }
        let fps = if hardware {
            fps.clamp(15, 60)
        } else {
            fps.clamp(15, 30)
        };
        let bitrate_bps = bitrate_bps.clamp(500_000, 35_000_000);

        let video_device: ID3D11VideoDevice = device
            .cast()
            .context("D3D11 device does not support ID3D11VideoDevice")?;
        let video_ctx: ID3D11VideoContext = ctx
            .cast()
            .context("D3D11 context does not support ID3D11VideoContext")?;

        let content_desc = D3D11_VIDEO_PROCESSOR_CONTENT_DESC {
            InputFrameFormat: D3D11_VIDEO_FRAME_FORMAT_PROGRESSIVE,
            InputWidth: source_w,
            InputHeight: source_h,
            OutputWidth: crop.out_w,
            OutputHeight: crop.out_h,
            Usage: D3D11_VIDEO_USAGE_OPTIMAL_SPEED,
            ..Default::default()
        };
        let vp_enum = unsafe {
            video_device
                .CreateVideoProcessorEnumerator(&content_desc)
                .context("CreateVideoProcessorEnumerator")?
        };
        let vp = unsafe {
            video_device
                .CreateVideoProcessor(&vp_enum, 0)
                .context("CreateVideoProcessor")?
        };

        let nv12_desc = D3D11_TEXTURE2D_DESC {
            Width: crop.out_w,
            Height: crop.out_h,
            MipLevels: 1,
            ArraySize: 1,
            Format: DXGI_FORMAT_NV12,
            SampleDesc: DXGI_SAMPLE_DESC {
                Count: 1,
                Quality: 0,
            },
            Usage: D3D11_USAGE_DEFAULT,
            BindFlags: D3D11_BIND_RENDER_TARGET.0 as u32,
            CPUAccessFlags: 0,
            MiscFlags: 0,
        };
        let out_view_desc = D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC {
            ViewDimension: D3D11_VPOV_DIMENSION_TEXTURE2D,
            Anonymous: D3D11_VIDEO_PROCESSOR_OUTPUT_VIEW_DESC_0 {
                Texture2D: D3D11_TEX2D_VPOV { MipSlice: 0 },
            },
        };
        let mut nv12_ring = Vec::with_capacity(NV12_RING_SIZE);
        for _ in 0..NV12_RING_SIZE {
            let mut tex = None;
            unsafe {
                device
                    .CreateTexture2D(&nv12_desc, None, Some(&mut tex))
                    .context("CreateTexture2D(NV12)")?;
            }
            let tex = tex.ok_or_else(|| anyhow!("CreateTexture2D(NV12) returned null"))?;
            let mut view = None;
            unsafe {
                video_device
                    .CreateVideoProcessorOutputView(&tex, &vp_enum, &out_view_desc, Some(&mut view))
                    .context("CreateVideoProcessorOutputView")?;
            }
            let view = view.ok_or_else(|| anyhow!("CreateVideoProcessorOutputView returned null"))?;
            nv12_ring.push((tex, view));
        }

        // Software fallback needs a CPU-readable staging NV12 surface.
        let nv12_staging = if !hardware {
            let staging_desc = D3D11_TEXTURE2D_DESC {
                Width: crop.out_w,
                Height: crop.out_h,
                MipLevels: 1,
                ArraySize: 1,
                Format: DXGI_FORMAT_NV12,
                SampleDesc: DXGI_SAMPLE_DESC {
                    Count: 1,
                    Quality: 0,
                },
                Usage: D3D11_USAGE_STAGING,
                BindFlags: 0,
                CPUAccessFlags: D3D11_CPU_ACCESS_READ.0 as u32,
                MiscFlags: 0,
            };
            let mut tex = None;
            unsafe {
                device
                    .CreateTexture2D(&staging_desc, None, Some(&mut tex))
                    .context("CreateTexture2D(NV12 staging)")?;
            }
            tex
        } else {
            None
        };

        // Create DXGI device manager for zero-copy HW MFT input.
        let mut reset_token = 0u32;
        let mut dxgi_mgr = None;
        unsafe {
            MFCreateDXGIDeviceManager(&mut reset_token, &mut dxgi_mgr)
                .context("MFCreateDXGIDeviceManager")?;
        }
        let dxgi_mgr = dxgi_mgr.ok_or_else(|| anyhow!("MFCreateDXGIDeviceManager returned null"))?;
        unsafe {
            dxgi_mgr
                .ResetDevice(&device, reset_token)
                .context("IMFDXGIDeviceManager::ResetDevice")?;
        }

        let mft: IMFTransform = unsafe { activate.ActivateObject().context("ActivateObject MFT")? };

        // Unlock Asynchronous MFTs (NVENC, Intel QSV, AMD AMF) before SetOutputType.
        let mut async_events: Option<IMFMediaEventGenerator> = None;
        if let Ok(attrs) = unsafe { mft.GetAttributes() } {
            let is_async = unsafe { attrs.GetUINT32(&MF_TRANSFORM_ASYNC).unwrap_or(0) != 0 };
            if is_async {
                unsafe {
                    let _ = attrs.SetUINT32(&MF_TRANSFORM_ASYNC_UNLOCK, 1);
                }
                async_events = mft.cast::<IMFMediaEventGenerator>().ok();
            }
        }

        if hardware {
            let unk: windows::core::IUnknown = dxgi_mgr.cast()?;
            unsafe {
                let _ = mft.ProcessMessage(MFT_MESSAGE_SET_D3D_MANAGER, unk.as_raw() as usize);
            }
        }

        let codec_api = mft.cast::<ICodecAPI>().ok();
        if let Some(api) = &codec_api {
            unsafe {
                let _ = api.SetValue(&CODECAPI_AVLowLatencyMode, &VARIANT::from(true));
                let _ = api.SetValue(&CODECAPI_AVEncMPVDefaultBPictureCount, &VARIANT::from(0u32));
                // Avoid periodic 1-2s IDR spikes; keyframes are driven on demand.
                let _ = api.SetValue(&CODECAPI_AVEncMPVGOPSize, &VARIANT::from(36000u32));
                let _ = api.SetValue(
                    &CODECAPI_AVEncCommonRateControlMode,
                    &VARIANT::from(eAVEncCommonRateControlMode_CBR.0 as u32),
                );
                let _ = api.SetValue(&CODECAPI_AVEncCommonMeanBitRate, &VARIANT::from(bitrate_bps));
                let _ = api.SetValue(
                    &CODECAPI_AVEncCommonBufferSize,
                    &VARIANT::from((bitrate_bps / 2).max(250_000)),
                );
            }
        }

        // Configure output media type (HEVC or H.264 High).
        let out_type: IMFMediaType = unsafe { MFCreateMediaType()? };
        let out_subtype = match codec {
            VideoCodec::Hevc => MFVideoFormat_HEVC,
            VideoCodec::H264 => MFVideoFormat_H264,
        };
        unsafe {
            out_type.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)?;
            out_type.SetGUID(&MF_MT_SUBTYPE, &out_subtype)?;
            out_type.SetUINT32(&MF_MT_AVG_BITRATE, bitrate_bps)?;
            out_type.SetUINT32(&MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive.0 as u32)?;
            out_type.SetUINT64(&MF_MT_FRAME_SIZE, pack_u64(crop.out_w, crop.out_h))?;
            out_type.SetUINT64(&MF_MT_FRAME_RATE, pack_u64(fps, 1))?;
            out_type.SetUINT64(&MF_MT_PIXEL_ASPECT_RATIO, pack_u64(1, 1))?;
            if codec == VideoCodec::H264 {
                let _ = out_type.SetUINT32(&MF_MT_MPEG2_PROFILE, eAVEncH264VProfile_High.0 as u32);
            }
            mft.SetOutputType(0, &out_type, 0)
                .context("MFT::SetOutputType")?;
        }

        // Configure input media type (NV12 BT.709 full-range matching VideoProcessor).
        let in_type: IMFMediaType = unsafe { MFCreateMediaType()? };
        unsafe {
            in_type.SetGUID(&MF_MT_MAJOR_TYPE, &MFMediaType_Video)?;
            in_type.SetGUID(&MF_MT_SUBTYPE, &MFVideoFormat_NV12)?;
            in_type.SetUINT32(&MF_MT_INTERLACE_MODE, MFVideoInterlace_Progressive.0 as u32)?;
            in_type.SetUINT64(&MF_MT_FRAME_SIZE, pack_u64(crop.out_w, crop.out_h))?;
            in_type.SetUINT64(&MF_MT_FRAME_RATE, pack_u64(fps, 1))?;
            in_type.SetUINT64(&MF_MT_PIXEL_ASPECT_RATIO, pack_u64(1, 1))?;
            let _ = in_type.SetUINT32(&MF_MT_YUV_MATRIX, MFVideoTransferMatrix_BT709.0 as u32);
            let _ = in_type.SetUINT32(&MF_MT_VIDEO_NOMINAL_RANGE, MFNominalRange_0_255.0 as u32);
            mft.SetInputType(0, &in_type, 0)
                .context("MFT::SetInputType")?;
        }

        unsafe {
            let _ = mft.ProcessMessage(MFT_MESSAGE_NOTIFY_BEGIN_STREAMING, 0);
            let _ = mft.ProcessMessage(MFT_MESSAGE_NOTIFY_START_OF_STREAM, 0);
        }

        let out_stream_info = unsafe { mft.GetOutputStreamInfo(0)? };
        let mft_provides_samples =
            (out_stream_info.dwFlags & MFT_OUTPUT_STREAM_PROVIDES_SAMPLES.0 as u32) != 0;
        let output_buf_size = out_stream_info.cbSize.max(512 * 1024);

        Ok(Self {
            device,
            ctx,
            video_device,
            video_ctx,
            vp_enum,
            vp,
            nv12_ring,
            nv12_staging,
            ring_idx: 0,
            _dxgi_mgr: dxgi_mgr,
            mft,
            async_events,
            codec_api,
            converter: AvccConverter::new(codec),
            mft_provides_samples,
            output_buf_size,
            crop,
            fps,
            frame_index: 0,
            hardware,
            encoder_name,
        })
    }

    pub fn force_keyframe(&self) {
        if let Some(api) = &self.codec_api {
            unsafe {
                let _ = api.SetValue(&CODECAPI_AVEncVideoForceKeyFrame, &VARIANT::from(1u32));
            }
        }
    }

    pub fn set_bitrate(&self, bps: u32) {
        let clamped = bps.clamp(500_000, 35_000_000);
        if let Some(api) = &self.codec_api {
            unsafe {
                let _ = api.SetValue(&CODECAPI_AVEncCommonMeanBitRate, &VARIANT::from(clamped));
                let _ = api.SetValue(
                    &CODECAPI_AVEncCommonBufferSize,
                    &VARIANT::from((clamped / 2).max(250_000)),
                );
            }
        }
    }

    pub fn encode_bgra_texture(&mut self, src: &ID3D11Texture2D) -> Result<Option<EncodedFrame>> {
        let slot = self.ring_idx % self.nv12_ring.len();
        self.ring_idx = self.ring_idx.wrapping_add(1);
        let (nv12_tex, nv12_out_view) = &self.nv12_ring[slot];

        // 1. GPU Viewport Crop + Scale + BGRA->NV12 BT.709 full-range conversion.
        let in_view_desc = D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC {
            FourCC: 0,
            ViewDimension: D3D11_VPIV_DIMENSION_TEXTURE2D,
            Anonymous: D3D11_VIDEO_PROCESSOR_INPUT_VIEW_DESC_0 {
                Texture2D: D3D11_TEX2D_VPIV {
                    MipSlice: 0,
                    ArraySlice: 0,
                },
            },
        };
        let mut in_view: Option<ID3D11VideoProcessorInputView> = None;
        unsafe {
            self.video_device
                .CreateVideoProcessorInputView(src, &self.vp_enum, &in_view_desc, Some(&mut in_view))
                .context("CreateVideoProcessorInputView")?;
        }
        let in_view = in_view.ok_or_else(|| anyhow!("null video processor input view"))?;

        let src_rect = RECT {
            left: self.crop.src_x as i32,
            top: self.crop.src_y as i32,
            right: (self.crop.src_x + self.crop.src_w) as i32,
            bottom: (self.crop.src_y + self.crop.src_h) as i32,
        };
        let dst_rect = RECT {
            left: 0,
            top: 0,
            right: self.crop.out_w as i32,
            bottom: self.crop.out_h as i32,
        };
        // D3D11_VIDEO_PROCESSOR_COLOR_SPACE bitfield:
        //   bit 2: YCbCr_Matrix = 1 (BT.709)
        //   bits 3..4: Nominal_Range = 2 (0-255 full range, matching MFNominalRange_0_255)
        let cs_out = D3D11_VIDEO_PROCESSOR_COLOR_SPACE {
            _bitfield: (1 << 2) | (2 << 3),
        };

        let mut streams = [D3D11_VIDEO_PROCESSOR_STREAM {
            Enable: true.into(),
            pInputSurface: std::mem::ManuallyDrop::new(Some(in_view)),
            ..Default::default()
        }];

        let blt_res = unsafe {
            self.video_ctx
                .VideoProcessorSetStreamSourceRect(&self.vp, 0, true, Some(&src_rect));
            self.video_ctx
                .VideoProcessorSetStreamDestRect(&self.vp, 0, true, Some(&dst_rect));
            self.video_ctx
                .VideoProcessorSetOutputTargetRect(&self.vp, true, Some(&dst_rect));
            self.video_ctx
                .VideoProcessorSetOutputColorSpace(&self.vp, &cs_out);
            let res = self.video_ctx.VideoProcessorBlt(&self.vp, nv12_out_view, 0, &streams);
            std::mem::ManuallyDrop::drop(&mut streams[0].pInputSurface);
            res
        };
        blt_res.context("VideoProcessorBlt")?;

        // 2. Build IMFSample (zero-copy DXGI surface for HW MFT; CPU staging buffer for SW MFT).
        let sample: IMFSample = unsafe { MFCreateSample()? };
        let buffer: IMFMediaBuffer = if self.hardware {
            unsafe {
                MFCreateDXGISurfaceBuffer(&ID3D11Texture2D::IID, nv12_tex, 0, false)
                    .context("MFCreateDXGISurfaceBuffer")?
            }
        } else {
            self.copy_nv12_to_memory_buffer(nv12_tex)?
        };
        unsafe {
            sample.AddBuffer(&buffer)?;
            let dur_100ns = 10_000_000i64 / self.fps as i64;
            let pts_100ns = self.frame_index as i64 * dur_100ns;
            sample.SetSampleTime(pts_100ns)?;
            sample.SetSampleDuration(dur_100ns)?;
            self.frame_index += 1;
        }

        // 3. Drive either Async MFT event loop or synchronous MFT.
        if let Some(evgen) = self.async_events.clone() {
            self.feed_and_drain_async(&evgen, &sample)
        } else {
            unsafe {
                self.mft
                    .ProcessInput(0, &sample, 0)
                    .context("MFT::ProcessInput")?;
            }
            self.drain_output()
        }
    }

    fn copy_nv12_to_memory_buffer(&self, nv12_tex: &ID3D11Texture2D) -> Result<IMFMediaBuffer> {
        let staging = self
            .nv12_staging
            .as_ref()
            .ok_or_else(|| anyhow!("missing NV12 staging texture for SW encoder"))?;
        let w = self.crop.out_w as usize;
        let h = self.crop.out_h as usize;
        let nv12_bytes = w * h * 3 / 2;
        let mem_buf = unsafe { MFCreateMemoryBuffer(nv12_bytes as u32)? };

        unsafe {
            self.ctx.CopyResource(staging, nv12_tex);
            let mut mapped = D3D11_MAPPED_SUBRESOURCE::default();
            self.ctx
                .Map(staging, 0, D3D11_MAP_READ, 0, Some(&mut mapped))
                .context("Map NV12 staging")?;
            let copy_res = (|| -> Result<()> {
                let mut dst_ptr: *mut u8 = ptr::null_mut();
                mem_buf.Lock(&mut dst_ptr, None, None)?;
                let pitch = mapped.RowPitch as usize;
                let src_base = mapped.pData as *const u8;
                // Copy Y plane (h rows of w bytes)
                for row in 0..h {
                    ptr::copy_nonoverlapping(
                        src_base.add(row * pitch),
                        dst_ptr.add(row * w),
                        w,
                    );
                }
                // Copy interleaved UV plane (h/2 rows of w bytes)
                let src_uv = src_base.add(h * pitch);
                let dst_uv = dst_ptr.add(h * w);
                for row in 0..(h / 2) {
                    ptr::copy_nonoverlapping(
                        src_uv.add(row * pitch),
                        dst_uv.add(row * w),
                        w,
                    );
                }
                mem_buf.Unlock()?;
                mem_buf.SetCurrentLength(nv12_bytes as u32)?;
                Ok(())
            })();
            self.ctx.Unmap(staging, 0);
            copy_res?;
        }
        Ok(mem_buf)
    }

    fn feed_and_drain_async(
        &mut self,
        evgen: &IMFMediaEventGenerator,
        sample: &IMFSample,
    ) -> Result<Option<EncodedFrame>> {
        let mut fed = false;
        let mut produced: Option<EncodedFrame> = None;

        for _ in 0..16 {
            let flags = if fed {
                MF_EVENT_FLAG_NO_WAIT
            } else {
                MEDIA_EVENT_GENERATOR_GET_EVENT_FLAGS(0)
            };
            let ev = match unsafe { evgen.GetEvent(flags) } {
                Ok(e) => e,
                Err(e) if e.code() == MF_E_NO_EVENTS_AVAILABLE => break,
                Err(e) => return Err(e.into()),
            };
            let ev_type = unsafe { ev.GetType()? };
            if ev_type == METransformNeedInput.0 as u32 && !fed {
                unsafe {
                    self.mft
                        .ProcessInput(0, sample, 0)
                        .context("Async MFT::ProcessInput")?;
                }
                fed = true;
            } else if ev_type == METransformHaveOutput.0 as u32 {
                if let Some(frame) = self.drain_output()? {
                    produced = Some(frame);
                }
                if fed {
                    break;
                }
            }
        }
        Ok(produced)
    }

    fn drain_output(&mut self) -> Result<Option<EncodedFrame>> {
        for _ in 0..2 {
            let out_sample: Option<IMFSample> = if self.mft_provides_samples {
                None
            } else {
                let s = unsafe { MFCreateSample()? };
                let b = unsafe { MFCreateMemoryBuffer(self.output_buf_size)? };
                unsafe { s.AddBuffer(&b)? };
                Some(s)
            };

            let mut out_buf = [MFT_OUTPUT_DATA_BUFFER {
                dwStreamID: 0,
                pSample: std::mem::ManuallyDrop::new(out_sample),
                dwStatus: 0,
                pEvents: std::mem::ManuallyDrop::new(None),
            }];
            let mut status = 0u32;
            let res = unsafe { self.mft.ProcessOutput(0, &mut out_buf, &mut status) };
            let sample_opt = unsafe { std::mem::ManuallyDrop::take(&mut out_buf[0].pSample) };
            let _events_opt = unsafe { std::mem::ManuallyDrop::take(&mut out_buf[0].pEvents) };

            if let Err(e) = res {
                if e.code() == MF_E_TRANSFORM_NEED_MORE_INPUT {
                    return Ok(None);
                }
                if e.code() == MF_E_TRANSFORM_STREAM_CHANGE {
                    if let Ok(new_type) = unsafe { self.mft.GetOutputAvailableType(0, 0) } {
                        unsafe {
                            let _ = self.mft.SetOutputType(0, &new_type, 0);
                            if let Ok(info) = self.mft.GetOutputStreamInfo(0) {
                                self.mft_provides_samples =
                                    (info.dwFlags & MFT_OUTPUT_STREAM_PROVIDES_SAMPLES.0 as u32) != 0;
                                self.output_buf_size = info.cbSize.max(512 * 1024);
                            }
                        }
                    }
                    continue;
                }
                return Err(e.into());
            }

            let Some(sample) = sample_opt else {
                return Ok(None);
            };
            let clean_point =
                unsafe { sample.GetUINT32(&MFSampleExtension_CleanPoint).unwrap_or(0) != 0 };
            let buf = unsafe { sample.ConvertToContiguousBuffer()? };
            let mut data_ptr: *mut u8 = ptr::null_mut();
            let mut cur_len = 0u32;
            unsafe {
                buf.Lock(&mut data_ptr, None, Some(&mut cur_len))?;
            }
            let bytes = unsafe { std::slice::from_raw_parts(data_ptr, cur_len as usize).to_vec() };
            unsafe {
                let _ = buf.Unlock();
            }
            if bytes.is_empty() {
                return Ok(None);
            }

            let au = self.converter.convert(&bytes, clean_point);
            if au.data.is_empty() {
                return Ok(None);
            }
            return Ok(Some(EncodedFrame {
                au,
                width: self.crop.out_w,
                height: self.crop.out_h,
                hevc: self.converter.codec() == VideoCodec::Hevc,
            }));
        }
        Ok(None)
    }
}

impl Drop for D3DVideoPipeline {
    fn drop(&mut self) {
        unsafe {
            let _ = self.mft.ProcessMessage(MFT_MESSAGE_NOTIFY_END_OF_STREAM, 0);
            let _ = self.mft.ProcessMessage(MFT_MESSAGE_COMMAND_FLUSH, 0);
        }
    }
}
