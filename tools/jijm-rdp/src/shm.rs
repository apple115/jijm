use anyhow::{anyhow, Context, Result};
use memmap2::MmapMut;
use std::fs::OpenOptions;
use std::sync::atomic::{AtomicU32, AtomicU64, Ordering};

const SHM_MAGIC: u32 = 0x4A524450;
const SHM_VERSION: u32 = 1;
const SHM_HEADER_SIZE: usize = 64;

pub struct ShmWriter {
    mmap: MmapMut,
    slot_bytes: usize,
    prev_dirty: Option<(u32, u32, u32, u32)>,
    last_dims: (u32, u32),
}

impl ShmWriter {
    pub fn open(path: &str) -> Result<Self> {
        let file = OpenOptions::new()
            .read(true)
            .write(true)
            .open(path)
            .with_context(|| format!("open shm file {path}"))?;
        let mmap = unsafe { MmapMut::map_mut(&file).context("mmap shm file")? };
        if mmap.len() < SHM_HEADER_SIZE {
            return Err(anyhow!("shm file too small"));
        }
        let magic = u32::from_le_bytes(mmap[0..4].try_into().unwrap());
        let ver = u32::from_le_bytes(mmap[4..8].try_into().unwrap());
        if magic != SHM_MAGIC || ver != SHM_VERSION {
            return Err(anyhow!("invalid shm header magic=0x{magic:x} ver={ver}"));
        }
        let slot_bytes = u32::from_le_bytes(mmap[48..52].try_into().unwrap()) as usize;
        if SHM_HEADER_SIZE + slot_bytes * 2 > mmap.len() {
            return Err(anyhow!("shm slot_bytes exceeds mapped file length"));
        }
        Ok(Self {
            mmap,
            slot_bytes,
            prev_dirty: None,
            last_dims: (0, 0),
        })
    }

    /// Writes an RGBA8888 source buffer (from IronRDP DecodedImage) into the
    /// inactive BGRA8888 slot for the dirty region, keeping double-buffered
    /// slots coherent, and atomically publishes the frame.
    pub fn write_rgba_dirty(
        &mut self,
        rgba: &[u8],
        w: u32,
        h: u32,
        dx: u32,
        dy: u32,
        dw: u32,
        dh: u32,
    ) -> Result<u64> {
        let stride = (w as usize) * 4;
        let need = stride * (h as usize);
        if w == 0 || h == 0 || need > self.slot_bytes || rgba.len() < need {
            return Err(anyhow!("frame {w}x{h} exceeds shm slot capacity {}", self.slot_bytes));
        }

        let front_idx = self.load_front_idx();
        let next_idx = (front_idx + 1) & 1;
        let base_off = SHM_HEADER_SIZE + (next_idx as usize) * self.slot_bytes;

        let full_copy = self.last_dims != (w, h);
        let copy_rect = if full_copy {
            (0, 0, w, h)
        } else {
            let cur = clamp_rect(dx, dy, dw, dh, w, h);
            match self.prev_dirty {
                Some(prev) => union_rect(cur, clamp_rect(prev.0, prev.1, prev.2, prev.3, w, h)),
                None => (0, 0, w, h),
            }
        };

        let (rx, ry, rw, rh) = copy_rect;
        for y in ry..(ry + rh) {
            let row_start = (y as usize) * stride + (rx as usize) * 4;
            let row_len = (rw as usize) * 4;
            let src = &rgba[row_start..row_start + row_len];
            let dst = &mut self.mmap[base_off + row_start..base_off + row_start + row_len];
            // Convert RGBA -> BGRA in a tight slice loop (auto-vectorized by LLVM).
            for (s, d) in src.chunks_exact(4).zip(dst.chunks_exact_mut(4)) {
                d[0] = s[2];
                d[1] = s[1];
                d[2] = s[0];
                d[3] = 0xFF;
            }
        }

        let pub_dirty = clamp_rect(dx, dy, dw, dh, w, h);
        self.mmap[8..12].copy_from_slice(&w.to_le_bytes());
        self.mmap[12..16].copy_from_slice(&h.to_le_bytes());
        self.mmap[16..20].copy_from_slice(&(stride as u32).to_le_bytes());
        self.mmap[32..36].copy_from_slice(&pub_dirty.0.to_le_bytes());
        self.mmap[36..40].copy_from_slice(&pub_dirty.1.to_le_bytes());
        self.mmap[40..44].copy_from_slice(&pub_dirty.2.to_le_bytes());
        self.mmap[44..48].copy_from_slice(&pub_dirty.3.to_le_bytes());

        self.store_front_idx(next_idx);
        let seq = self.inc_frame_seq();
        self.prev_dirty = Some(pub_dirty);
        self.last_dims = (w, h);
        Ok(seq)
    }

    fn load_front_idx(&self) -> u32 {
        unsafe {
            let ptr = self.mmap.as_ptr().add(20) as *const AtomicU32;
            (*ptr).load(Ordering::Acquire) & 1
        }
    }

    fn store_front_idx(&self, v: u32) {
        unsafe {
            let ptr = self.mmap.as_ptr().add(20) as *const AtomicU32;
            (*ptr).store(v & 1, Ordering::Release);
        }
    }

    fn inc_frame_seq(&self) -> u64 {
        unsafe {
            let ptr = self.mmap.as_ptr().add(24) as *const AtomicU64;
            (*ptr).fetch_add(1, Ordering::Release) + 1
        }
    }
}

fn clamp_rect(x: u32, y: u32, w: u32, h: u32, max_w: u32, max_h: u32) -> (u32, u32, u32, u32) {
    let x0 = x.min(max_w);
    let y0 = y.min(max_h);
    let x1 = x.saturating_add(w).min(max_w);
    let y1 = y.saturating_add(h).min(max_h);
    (x0, y0, x1.saturating_sub(x0), y1.saturating_sub(y0))
}

fn union_rect(a: (u32, u32, u32, u32), b: (u32, u32, u32, u32)) -> (u32, u32, u32, u32) {
    if a.2 == 0 || a.3 == 0 {
        return b;
    }
    if b.2 == 0 || b.3 == 0 {
        return a;
    }
    let x0 = a.0.min(b.0);
    let y0 = a.1.min(b.1);
    let x1 = (a.0 + a.2).max(b.0 + b.2);
    let y1 = (a.1 + a.3).max(b.1 + b.3);
    (x0, y0, x1 - x0, y1 - y0)
}
