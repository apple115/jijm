#![cfg(windows)]

use crate::d3d_pipeline::create_d3d11_device_for_adapter;
use crate::vdd::display_device_name_for_id;
use anyhow::{anyhow, Context, Result};
use windows::core::Interface;
use windows::Win32::Foundation::E_ACCESSDENIED;
use windows::Win32::Graphics::Direct3D11::{
    ID3D11Device, ID3D11DeviceContext, ID3D11Texture2D, D3D11_TEXTURE2D_DESC, D3D11_USAGE_DEFAULT,
};
use windows::Win32::Graphics::Dxgi::{
    CreateDXGIFactory1, IDXGIAdapter1, IDXGIFactory1, IDXGIOutput, IDXGIOutput1,
    IDXGIOutputDuplication, IDXGIResource, DXGI_ERROR_ACCESS_LOST, DXGI_ERROR_DEVICE_REMOVED,
    DXGI_ERROR_DEVICE_RESET, DXGI_ERROR_NOT_FOUND, DXGI_ERROR_WAIT_TIMEOUT,
    DXGI_OUTDUPL_FRAME_INFO,
};

pub enum AcquireOutcome {
    Frame(ID3D11Texture2D),
    Timeout,
    AccessLost,
    DeviceRemoved,
}

pub struct DxgiDuplicator {
    pub device: ID3D11Device,
    pub ctx: ID3D11DeviceContext,
    target_device_name: Option<String>,
    duplication: Option<IDXGIOutputDuplication>,
    pub width: u32,
    pub height: u32,
    staging_copy: Option<ID3D11Texture2D>,
    delivered_initial_frame: bool,
}

fn wide_to_string(buf: &[u16]) -> String {
    let end = buf.iter().position(|&c| c == 0).unwrap_or(buf.len());
    String::from_utf16_lossy(&buf[..end])
}

/// Finds the DXGI adapter and output matching `target_name` (supporting IddCx
/// virtual display drivers that live on their own DXGI adapter), falling back
/// to Adapter 0 / Output 0 when `target_name` is None.
fn find_adapter_and_output(target_name: Option<&str>) -> Result<(IDXGIAdapter1, IDXGIOutput, u32, u32)> {
    let factory: IDXGIFactory1 = unsafe { CreateDXGIFactory1().context("CreateDXGIFactory1")? };
    let mut fallback: Option<(IDXGIAdapter1, IDXGIOutput, u32, u32)> = None;

    let mut a_idx = 0u32;
    loop {
        let adapter = match unsafe { factory.EnumAdapters1(a_idx) } {
            Ok(a) => a,
            Err(e) if e.code() == DXGI_ERROR_NOT_FOUND => break,
            Err(e) => return Err(e.into()),
        };
        a_idx += 1;

        let mut o_idx = 0u32;
        loop {
            let output = match unsafe { adapter.EnumOutputs(o_idx) } {
                Ok(o) => o,
                Err(e) if e.code() == DXGI_ERROR_NOT_FOUND => break,
                Err(e) => return Err(e.into()),
            };
            o_idx += 1;

            let desc = unsafe { output.GetDesc()? };
            let w = (desc.DesktopCoordinates.right - desc.DesktopCoordinates.left).max(16) as u32;
            let h = (desc.DesktopCoordinates.bottom - desc.DesktopCoordinates.top).max(16) as u32;
            let name = wide_to_string(&desc.DeviceName);

            if let Some(want) = target_name {
                if name.eq_ignore_ascii_case(want) {
                    return Ok((adapter, output, w, h));
                }
            } else {
                return Ok((adapter, output, w, h));
            }
            if fallback.is_none() {
                fallback = Some((adapter.clone(), output, w, h));
            }
        }
    }

    fallback.ok_or_else(|| anyhow!("no active DXGI output found"))
}

impl DxgiDuplicator {
    pub fn new(display_id: u32) -> Result<Self> {
        let target_device_name = display_device_name_for_id(display_id);
        let (adapter, output, width, height) = find_adapter_and_output(target_device_name.as_deref())?;
        let (device, ctx) = create_d3d11_device_for_adapter(Some(&adapter))?;
        let output1: IDXGIOutput1 = output.cast()?;
        let dup = unsafe {
            output1
                .DuplicateOutput(&device)
                .context("IDXGIOutput1::DuplicateOutput")?
        };
        Ok(Self {
            device,
            ctx,
            target_device_name,
            duplication: Some(dup),
            width,
            height,
            staging_copy: None,
            delivered_initial_frame: false,
        })
    }

    pub fn try_recreate_duplication(&mut self) -> Result<()> {
        self.duplication = None;
        self.staging_copy = None;
        self.delivered_initial_frame = false;
        let (_adapter, output, width, height) =
            find_adapter_and_output(self.target_device_name.as_deref())?;
        let output1: IDXGIOutput1 = output.cast()?;
        let dup = unsafe { output1.DuplicateOutput(&self.device)? };
        self.duplication = Some(dup);
        self.width = width;
        self.height = height;
        Ok(())
    }

    /// Acquires the next desktop frame directly on GPU as a BGRA ID3D11Texture2D.
    /// Skips cursor-only updates (`LastPresentTime == 0 && AccumulatedFrames == 0`)
    /// so static desktops incur zero wasted GPU encoding.
    pub fn acquire_texture(&mut self, timeout_ms: u32) -> Result<AcquireOutcome> {
        let Some(dup) = self.duplication.as_ref() else {
            return Ok(AcquireOutcome::AccessLost);
        };
        let mut info = DXGI_OUTDUPL_FRAME_INFO::default();
        let mut resource: Option<IDXGIResource> = None;
        let res = unsafe { dup.AcquireNextFrame(timeout_ms, &mut info, &mut resource) };
        match res {
            Ok(()) => {}
            Err(e) if e.code() == DXGI_ERROR_WAIT_TIMEOUT => return Ok(AcquireOutcome::Timeout),
            Err(e) if e.code() == DXGI_ERROR_ACCESS_LOST || e.code() == E_ACCESSDENIED => {
                self.duplication = None;
                self.delivered_initial_frame = false;
                return Ok(AcquireOutcome::AccessLost);
            }
            Err(e)
                if e.code() == DXGI_ERROR_DEVICE_REMOVED || e.code() == DXGI_ERROR_DEVICE_RESET =>
            {
                self.duplication = None;
                return Ok(AcquireOutcome::DeviceRemoved);
            }
            Err(e) => return Err(e.into()),
        }

        // Skip cursor-only / non-present frames (zero idle encoding), but
        // always deliver the first acquired frame: DuplicateOutput's initial
        // snapshot often reports LastPresentTime == 0 && AccumulatedFrames == 0,
        // and skipping it leaves a static desktop permanently black.
        if self.delivered_initial_frame
            && info.LastPresentTime == 0
            && info.AccumulatedFrames == 0
        {
            unsafe {
                let _ = dup.ReleaseFrame();
            }
            return Ok(AcquireOutcome::Timeout);
        }

        let copy_res = (|| -> Result<ID3D11Texture2D> {
            let res =
                resource.ok_or_else(|| anyhow!("DXGI AcquireNextFrame returned null resource"))?;
            let src: ID3D11Texture2D = res.cast()?;
            let mut desc = D3D11_TEXTURE2D_DESC::default();
            unsafe { src.GetDesc(&mut desc) };

            let need_new = match &self.staging_copy {
                None => true,
                Some(existing) => {
                    let mut ed = D3D11_TEXTURE2D_DESC::default();
                    unsafe { existing.GetDesc(&mut ed) };
                    ed.Width != desc.Width || ed.Height != desc.Height || ed.Format != desc.Format
                }
            };
            if need_new {
                let copy_desc = D3D11_TEXTURE2D_DESC {
                    Width: desc.Width,
                    Height: desc.Height,
                    MipLevels: 1,
                    ArraySize: 1,
                    Format: desc.Format,
                    SampleDesc: desc.SampleDesc,
                    Usage: D3D11_USAGE_DEFAULT,
                    BindFlags: 0,
                    CPUAccessFlags: 0,
                    MiscFlags: 0,
                };
                let mut tex = None;
                unsafe {
                    self.device
                        .CreateTexture2D(&copy_desc, None, Some(&mut tex))
                        .context("CreateTexture2D desktop copy")?;
                }
                self.staging_copy = tex;
                self.width = desc.Width;
                self.height = desc.Height;
            }
            let dst = self
                .staging_copy
                .as_ref()
                .ok_or_else(|| anyhow!("missing desktop copy texture"))?
                .clone();
            unsafe {
                self.ctx.CopyResource(&dst, &src);
            }
            Ok(dst)
        })();

        unsafe {
            let _ = dup.ReleaseFrame();
        }
        let out = copy_res.map(AcquireOutcome::Frame);
        if out.is_ok() {
            self.delivered_initial_frame = true;
        }
        out
    }
}
