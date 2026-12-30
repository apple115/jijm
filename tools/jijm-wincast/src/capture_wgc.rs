#![cfg(windows)]

use anyhow::{Context, Result};
use windows::core::{factory, Interface};
use windows::Graphics::Capture::{
    Direct3D11CaptureFramePool, GraphicsCaptureItem, GraphicsCaptureSession,
};
use windows::Graphics::DirectX::Direct3D11::IDirect3DDevice;
use windows::Graphics::DirectX::DirectXPixelFormat;
use windows::Win32::Foundation::HWND;
use windows::Win32::Graphics::Direct3D11::{ID3D11Device, ID3D11Texture2D};
use windows::Win32::Graphics::Dxgi::IDXGIDevice;
use windows::Win32::System::WinRT::Direct3D11::{
    CreateDirect3D11DeviceFromDXGIDevice, IDirect3DDxgiInterfaceAccess,
};
use windows::Win32::System::WinRT::Graphics::Capture::IGraphicsCaptureItemInterop;
use windows::Win32::System::WinRT::{RoInitialize, RO_INIT_MULTITHREADED};

pub struct WgcWindowCapture {
    frame_pool: Direct3D11CaptureFramePool,
    _session: GraphicsCaptureSession,
    pub width: u32,
    pub height: u32,
}

impl WgcWindowCapture {
    pub fn new(device: &ID3D11Device, hwnd_raw: u32, hide_cursor: bool) -> Result<Self> {
        unsafe {
            let _ = RoInitialize(RO_INIT_MULTITHREADED);
        }
        let dxgi_device: IDXGIDevice = device.cast()?;
        let inspectable = unsafe {
            CreateDirect3D11DeviceFromDXGIDevice(&dxgi_device)
                .context("CreateDirect3D11DeviceFromDXGIDevice")?
        };
        let d3d_winrt: IDirect3DDevice = inspectable.cast()?;

        let interop = factory::<GraphicsCaptureItem, IGraphicsCaptureItemInterop>()
            .context("IGraphicsCaptureItemInterop factory")?;
        let hwnd = HWND(hwnd_raw as usize as *mut _);
        let item: GraphicsCaptureItem = unsafe {
            interop
                .CreateForWindow(hwnd)
                .context("IGraphicsCaptureItemInterop::CreateForWindow")?
        };
        let size = item.Size()?;
        let frame_pool = Direct3D11CaptureFramePool::CreateFreeThreaded(
            &d3d_winrt,
            DirectXPixelFormat::B8G8R8A8UIntNormalized,
            2,
            size,
        )
        .context("Direct3D11CaptureFramePool::CreateFreeThreaded")?;
        let session = frame_pool
            .CreateCaptureSession(&item)
            .context("CreateCaptureSession")?;
        let _ = session.SetIsCursorCaptureEnabled(!hide_cursor);
        let _ = session.SetIsBorderRequired(false);
        session.StartCapture().context("StartCapture")?;

        Ok(Self {
            frame_pool,
            _session: session,
            width: size.Width.max(16) as u32,
            height: size.Height.max(16) as u32,
        })
    }

    pub fn try_acquire_texture(&mut self) -> Result<Option<ID3D11Texture2D>> {
        let Ok(frame) = self.frame_pool.TryGetNextFrame() else {
            return Ok(None);
        };
        let size = frame.ContentSize()?;
        self.width = size.Width.max(16) as u32;
        self.height = size.Height.max(16) as u32;
        let surface = frame.Surface()?;
        let access: IDirect3DDxgiInterfaceAccess = surface.cast()?;
        let tex: ID3D11Texture2D = unsafe { access.GetInterface()? };
        Ok(Some(tex))
    }
}
