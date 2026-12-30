mod annexb;
mod keymap;
mod png_util;
mod proto;

#[cfg(windows)]
mod capture_dxgi;
#[cfg(windows)]
mod capture_wgc;
#[cfg(windows)]
mod d3d_pipeline;
#[cfg(windows)]
mod input_cursor;
#[cfg(windows)]
mod vdd;
#[cfg(windows)]
mod win_impl;
#[cfg(windows)]
mod windows_apps;

fn main() -> anyhow::Result<()> {
    #[cfg(windows)]
    {
        return win_impl::run();
    }
    #[cfg(not(windows))]
    {
        anyhow::bail!("jijm-wincast only runs on Windows");
    }
}
