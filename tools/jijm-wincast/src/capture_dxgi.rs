#![cfg(windows)]

use anyhow::{anyhow, Context, Result};
use windows::core::Interface;
use windows::Win32::Graphics::Direct3D11::{
    ID3D11Device, ID3D11DeviceContext, ID3D11Texture2D, D3D11_TEXTURE2D_DESC, D3D11_USAGE_DEFAULT,
};
use windows::Win32::Graphics::Dxgi::{
    IDXGIAdapter, IDXGIDevice, IDXGIOutput, IDXGIOutput1, IDXGIOutputDuplication, IDXGIResource,
    DXGI_ERROR_ACCESS_LOST, DXGI_ERROR_WAIT_TIMEOUT, DXGI_OUTDUPL_FRAME_INFO,
};

pub struct DxgiDuplicator {
    device: ID3D11Device,
    ctx: ID3D11DeviceContext,
    display_index: u32,
    duplication: IDXGIOutputDuplication,
    pub width: u32,
    pub height: u32,
    staging_copy: Option<ID3D11Texture2D>,
}

impl DxgiDuplicator {
    pub fn new(device: ID3D11Device, ctx: ID3D11DeviceContext, display_id: u32) -> Result<Self> {
        let display_index = display_id.saturating_sub(1);
        let (duplication, width, height) = create_duplication(&device, display_index)?;
        Ok(Self {
            device,
            ctx,
            display_index,
            duplication,
            width,
            height,
            staging_copy: None,
        })
    }

    pub fn recreate(&mut self) -> Result<()> {
        let (duplication, width, height) = create_duplication(&self.device, self.display_index)?;
        self.duplication = duplication;
        self.width = width;
        self.height = height;
        self.staging_copy = None;
        Ok(())
    }

    /// Acquires the next desktop frame directly on GPU as a BGRA ID3D11Texture2D.
    /// Automatically recovers on `DXGI_ERROR_ACCESS_LOST` (UAC / sleep / mode switch).
    pub fn acquire_texture(&mut self, timeout_ms: u32) -> Result<Option<ID3D11Texture2D>> {
        let mut info = DXGI_OUTDUPL_FRAME_INFO::default();
        let mut resource: Option<IDXGIResource> = None;
        let res = unsafe {
            self.duplication
                .AcquireNextFrame(timeout_ms, &mut info, &mut resource)
        };
        match res {
            Ok(()) => {}
            Err(e) if e.code() == DXGI_ERROR_WAIT_TIMEOUT => return Ok(None),
            Err(e) if e.code() == DXGI_ERROR_ACCESS_LOST => {
                self.recreate()?;
                return Ok(None);
            }
            Err(e) => return Err(e.into()),
        }

        let copy_res = (|| -> Result<ID3D11Texture2D> {
            let res = resource.ok_or_else(|| anyhow!("DXGI AcquireNextFrame returned null resource"))?;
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
            let _ = self.duplication.ReleaseFrame();
        }
        copy_res.map(Some)
    }
}

fn create_duplication(
    device: &ID3D11Device,
    display_index: u32,
) -> Result<(IDXGIOutputDuplication, u32, u32)> {
    let dxgi_device: IDXGIDevice = device.cast()?;
    let adapter: IDXGIAdapter = unsafe { dxgi_device.GetAdapter()? };
    let output: IDXGIOutput = unsafe {
        adapter
            .EnumOutputs(display_index)
            .or_else(|_| adapter.EnumOutputs(0))
            .context("IDXGIAdapter::EnumOutputs")?
    };
    let desc = unsafe { output.GetDesc()? };
    let width = (desc.DesktopCoordinates.right - desc.DesktopCoordinates.left).max(16) as u32;
    let height = (desc.DesktopCoordinates.bottom - desc.DesktopCoordinates.top).max(16) as u32;
    let output1: IDXGIOutput1 = output.cast()?;
    let dup = unsafe {
        output1
            .DuplicateOutput(device)
            .context("IDXGIOutput1::DuplicateOutput")?
    };
    Ok((dup, width, height))
}
