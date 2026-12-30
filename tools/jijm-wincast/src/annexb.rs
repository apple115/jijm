/// Converts Annex-B H.264 / HEVC byte streams (as emitted by Media Foundation MFTs)
/// into 4-byte big-endian AVCC length-prefixed access units matching Apple VideoToolbox
/// (`internal/screencast/h264_darwin.go`) and iOS `ioscast`.

#[derive(Debug, Clone, Copy, PartialEq, Eq)]
pub enum VideoCodec {
    H264,
    Hevc,
}

#[derive(Debug, Clone)]
pub struct AvccAccessUnit {
    pub data: Vec<u8>,
    pub keyframe: bool,
}

#[derive(Debug, Clone)]
pub struct AvccConverter {
    codec: VideoCodec,
    vps: Option<Vec<u8>>,
    sps: Option<Vec<u8>>,
    pps: Option<Vec<u8>>,
}

impl AvccConverter {
    pub fn new(codec: VideoCodec) -> Self {
        Self {
            codec,
            vps: None,
            sps: None,
            pps: None,
        }
    }

    #[allow(dead_code)]
    pub fn codec(&self) -> VideoCodec {
        self.codec
    }

    /// Splits an Annex-B buffer into raw NAL units and packs them into 4-byte AVCC.
    /// Caches SPS/PPS (H.264) or VPS/SPS/PPS (HEVC) and ensures keyframes always
    /// begin with the required parameter sets.
    pub fn convert(&mut self, annexb: &[u8], mft_clean_point: bool) -> AvccAccessUnit {
        let nalus = split_annexb_nalus(annexb);
        let mut is_keyframe = mft_clean_point;
        let mut has_vps = false;
        let mut has_sps = false;
        let mut has_pps = false;
        let mut slices: Vec<&[u8]> = Vec::with_capacity(nalus.len());

        for nalu in nalus {
            if nalu.is_empty() {
                continue;
            }
            match self.codec {
                VideoCodec::H264 => {
                    let nal_type = nalu[0] & 0x1F;
                    match nal_type {
                        7 => {
                            self.sps = Some(nalu.to_vec());
                            has_sps = true;
                            slices.push(nalu);
                        }
                        8 => {
                            self.pps = Some(nalu.to_vec());
                            has_pps = true;
                            slices.push(nalu);
                        }
                        9 | 12 => {
                            // Skip AUD (9) and Filler Data (12).
                        }
                        5 => {
                            is_keyframe = true;
                            slices.push(nalu);
                        }
                        _ => slices.push(nalu),
                    }
                }
                VideoCodec::Hevc => {
                    let nal_type = (nalu[0] >> 1) & 0x3F;
                    match nal_type {
                        32 => {
                            self.vps = Some(nalu.to_vec());
                            has_vps = true;
                            slices.push(nalu);
                        }
                        33 => {
                            self.sps = Some(nalu.to_vec());
                            has_sps = true;
                            slices.push(nalu);
                        }
                        34 => {
                            self.pps = Some(nalu.to_vec());
                            has_pps = true;
                            slices.push(nalu);
                        }
                        35 | 38 => {
                            // Skip HEVC AUD (35) and Filler Data (38).
                        }
                        16..=21 => {
                            // BLA / IDR / CRA IRAP keyframe NALUs.
                            is_keyframe = true;
                            slices.push(nalu);
                        }
                        _ => slices.push(nalu),
                    }
                }
            }
        }

        let mut out = Vec::with_capacity(annexb.len() + 64);
        if is_keyframe {
            match self.codec {
                VideoCodec::H264 => {
                    if !has_sps {
                        if let Some(sps) = &self.sps {
                            push_avcc_nalu(&mut out, sps);
                        }
                    }
                    if !has_pps {
                        if let Some(pps) = &self.pps {
                            push_avcc_nalu(&mut out, pps);
                        }
                    }
                }
                VideoCodec::Hevc => {
                    if !has_vps {
                        if let Some(vps) = &self.vps {
                            push_avcc_nalu(&mut out, vps);
                        }
                    }
                    if !has_sps {
                        if let Some(sps) = &self.sps {
                            push_avcc_nalu(&mut out, sps);
                        }
                    }
                    if !has_pps {
                        if let Some(pps) = &self.pps {
                            push_avcc_nalu(&mut out, pps);
                        }
                    }
                }
            }
        }

        for nalu in slices {
            push_avcc_nalu(&mut out, nalu);
        }

        AvccAccessUnit {
            data: out,
            keyframe: is_keyframe,
        }
    }
}

fn push_avcc_nalu(out: &mut Vec<u8>, nalu: &[u8]) {
    out.extend_from_slice(&(nalu.len() as u32).to_be_bytes());
    out.extend_from_slice(nalu);
}

/// Extracts NAL units separated by 3-byte (`00 00 01`) or 4-byte (`00 00 00 01`) start codes.
pub fn split_annexb_nalus(buf: &[u8]) -> Vec<&[u8]> {
    let mut starts: Vec<(usize, usize)> = Vec::new();
    let mut i = 0;
    while i + 2 < buf.len() {
        if buf[i] == 0 && buf[i + 1] == 0 {
            if buf[i + 2] == 1 {
                starts.push((i, i + 3));
                i += 3;
                continue;
            }
            if i + 3 < buf.len() && buf[i + 2] == 0 && buf[i + 3] == 1 {
                starts.push((i, i + 4));
                i += 4;
                continue;
            }
        }
        i += 1;
    }

    let mut nalus = Vec::with_capacity(starts.len());
    for idx in 0..starts.len() {
        let payload_start = starts[idx].1;
        let payload_end = if idx + 1 < starts.len() {
            starts[idx + 1].0
        } else {
            buf.len()
        };
        if payload_start < payload_end {
            nalus.push(&buf[payload_start..payload_end]);
        }
    }
    nalus
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn h264_annexb_to_avcc_caches_and_prepends_sps_pps() {
        let mut conv = AvccConverter::new(VideoCodec::H264);
        // First keyframe includes 4-byte and 3-byte start codes + AUD + SPS + PPS + IDR.
        let mut frame1 = Vec::new();
        frame1.extend_from_slice(&[0, 0, 0, 1, 0x09, 0x10]); // AUD (stripped)
        frame1.extend_from_slice(&[0, 0, 0, 1, 0x67, 0x64, 0x00, 0x28]); // SPS
        frame1.extend_from_slice(&[0, 0, 1, 0x68, 0xEE, 0x3C, 0x80]); // PPS
        frame1.extend_from_slice(&[0, 0, 0, 1, 0x65, 0x88, 0x84]); // IDR

        let au1 = conv.convert(&frame1, false);
        assert!(au1.keyframe);
        assert_eq!(
            au1.data,
            vec![
                0, 0, 0, 4, 0x67, 0x64, 0x00, 0x28, // SPS
                0, 0, 0, 4, 0x68, 0xEE, 0x3C, 0x80, // PPS
                0, 0, 0, 3, 0x65, 0x88, 0x84, // IDR
            ]
        );

        // Second IDR without inline SPS/PPS gets cached SPS/PPS prepended automatically.
        let frame2 = vec![0, 0, 0, 1, 0x65, 0xAA, 0xBB];
        let au2 = conv.convert(&frame2, false);
        assert!(au2.keyframe);
        assert_eq!(
            au2.data,
            vec![
                0, 0, 0, 4, 0x67, 0x64, 0x00, 0x28, // cached SPS
                0, 0, 0, 4, 0x68, 0xEE, 0x3C, 0x80, // cached PPS
                0, 0, 0, 3, 0x65, 0xAA, 0xBB, // IDR
            ]
        );

        // Non-IDR P-frame does NOT prepend SPS/PPS.
        let frame3 = vec![0, 0, 1, 0x41, 0x9A, 0x01];
        let au3 = conv.convert(&frame3, false);
        assert!(!au3.keyframe);
        assert_eq!(au3.data, vec![0, 0, 0, 3, 0x41, 0x9A, 0x01]);
    }

    #[test]
    fn hevc_annexb_to_avcc_handles_vps_sps_pps_and_idr() {
        let mut conv = AvccConverter::new(VideoCodec::Hevc);
        // HEVC NAL header byte 0 = (nal_type << 1): VPS=32->0x40, SPS=33->0x42, PPS=34->0x44, IDR_W_RADL=19->0x26.
        let mut frame1 = Vec::new();
        frame1.extend_from_slice(&[0, 0, 0, 1, 0x40, 0x01, 0x0C]); // VPS
        frame1.extend_from_slice(&[0, 0, 0, 1, 0x42, 0x01, 0x01, 0x60]); // SPS
        frame1.extend_from_slice(&[0, 0, 0, 1, 0x44, 0x01, 0xC1]); // PPS
        frame1.extend_from_slice(&[0, 0, 1, 0x26, 0x01, 0xAF, 0x00]); // IDR

        let au1 = conv.convert(&frame1, false);
        assert!(au1.keyframe);
        assert_eq!(
            au1.data,
            vec![
                0, 0, 0, 3, 0x40, 0x01, 0x0C,
                0, 0, 0, 4, 0x42, 0x01, 0x01, 0x60,
                0, 0, 0, 3, 0x44, 0x01, 0xC1,
                0, 0, 0, 4, 0x26, 0x01, 0xAF, 0x00,
            ]
        );

        // Subsequent IDR without parameter sets gets cached VPS/SPS/PPS prepended.
        let au2 = conv.convert(&[0, 0, 0, 1, 0x26, 0x01, 0x11], false);
        assert!(au2.keyframe);
        assert_eq!(&au2.data[0..7], &[0, 0, 0, 3, 0x40, 0x01, 0x0C]);
        assert_eq!(&au2.data[7..15], &[0, 0, 0, 4, 0x42, 0x01, 0x01, 0x60]);
        assert_eq!(&au2.data[15..22], &[0, 0, 0, 3, 0x44, 0x01, 0xC1]);
        assert_eq!(&au2.data[22..], &[0, 0, 0, 3, 0x26, 0x01, 0x11]);
    }
}
