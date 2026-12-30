package remote

import (
	"encoding/binary"
	"errors"
)

// Cast frame transport over QUIC datagrams (RFC 9221).
//
// On a reliable stream, a congested link retransmits stale P-frame bytes
// and newer frames queue behind them (head-of-line blocking). Datagrams
// invert that: every chunk is best-effort, lost chunks lose the whole
// frame, and the receiver asks for a fresh keyframe — stale bytes are
// never put on the wire twice. The sender's pacer still meters the rate;
// QUIC congestion control applies to datagrams as well.
//
// Wire format (plaintext, before SealDatagramS2C):
//
//	header datagram: 'H' | seq32 | count16 | headerPayload
//	chunk datagram:  'C' | seq32 | idx16 | count16 | data
//
// headerPayload is packScreenCastFrame(header, nil) output, so a
// reassembled frame feeds the existing dispatchBinary parser unchanged.
// The AEAD nonce (seq argument of SealDatagramS2C) is derived by
// castDatagramNonce as (frameSeq32 << 16) | chunkIdx (0xffff for the
// header), so nonces are unique per datagram without persistent state.

const (
	castDatagramChunkData = 892 // payload bytes per chunk datagram
	castDatagramMaxChunks = 0xffff
	castHeaderDatagramIdx = 0xffff
	// Per-datagram send timestamps (unix-nano, sender clock) live at
	// fixed offsets in the plaintext; the receiver turns them into
	// one-way-delay samples (min-filtered against clock skew) for
	// the rate controller — chunk-granularity queue measurement.
	castHeaderPrefixLen = 15 // 'H' seq32 count16 sentNS64
	castChunkPrefixLen  = 17 // 'C' seq32 idx16 count16 sentNS64
	castHeaderStampOff  = 7
	castChunkStampOff   = 9
	castStampSize       = 8
)

var errCastDatagramTooLarge = errors.New("remote: cast frame does not fit datagram transport")

func castDatagramNonce(frameSeq uint64, idx uint16) uint64 {
	return uint64(uint32(frameSeq))<<16 | uint64(idx)
}

// packCastDatagramFrame splits one frame into header + chunk plaintexts.
// ok=false means the frame exceeds datagram limits; caller falls back to
// the reliable stream for that frame.
func packCastDatagramFrame(seq uint64, headerPayload, data []byte) (headerPlain []byte, chunkPlains [][]byte, err error) {
	count := (len(data) + castDatagramChunkData - 1) / castDatagramChunkData
	if count > castDatagramMaxChunks || castHeaderPrefixLen+len(headerPayload) > datagramMaxPlaintext {
		return nil, nil, errCastDatagramTooLarge
	}
	seq32 := uint32(seq)
	headerPlain = make([]byte, castHeaderPrefixLen+len(headerPayload))
	headerPlain[0] = 'H'
	binary.BigEndian.PutUint32(headerPlain[1:5], seq32)
	binary.BigEndian.PutUint16(headerPlain[5:7], uint16(count))
	copy(headerPlain[castHeaderPrefixLen:], headerPayload)
	for i := range count {
		lo := i * castDatagramChunkData
		hi := min(lo+castDatagramChunkData, len(data))
		plain := make([]byte, castChunkPrefixLen+hi-lo)
		plain[0] = 'C'
		binary.BigEndian.PutUint32(plain[1:5], seq32)
		binary.BigEndian.PutUint16(plain[5:7], uint16(i))
		binary.BigEndian.PutUint16(plain[7:9], uint16(count))
		copy(plain[castChunkPrefixLen:], data[lo:hi])
		chunkPlains = append(chunkPlains, plain)
	}
	return headerPlain, chunkPlains, nil
}

// castReassembler holds at most one in-flight frame (the newest). Datagrams
// may arrive out of order or not at all; when a newer header arrives, the
// previous incomplete frame is reported dropped so the caller can count
// the gap and request a keyframe.
type castReassembler struct {
	has      bool
	seq      uint32
	count    int
	header   []byte
	chunks   [][]byte
	received int
}

func (r *castReassembler) reset() {
	r.has = false
	r.seq = 0
	r.count = 0
	r.header = nil
	r.chunks = nil
	r.received = 0
}

// feed consumes one opened datagram plaintext. It returns a completed
// frame plaintext (headerPayload || data) when the last missing chunk
// arrives, and dropped=true with the lost frame's seq when a newer
// header supersedes an incomplete frame.
func (r *castReassembler) feed(plain []byte) (completed []byte, droppedSeq uint32, dropped bool) {
	if len(plain) < 1 {
		return nil, 0, false
	}
	switch plain[0] {
	case 'H':
		if len(plain) < castHeaderPrefixLen {
			return nil, 0, false
		}
		seq := binary.BigEndian.Uint32(plain[1:5])
		count := int(binary.BigEndian.Uint16(plain[5:7]))
		if r.has && seq == r.seq {
			return nil, 0, false // duplicate header, keep chunks
		}
		if r.has {
			droppedSeq, dropped = r.seq, true
		}
		r.has = true
		r.seq = seq
		r.count = count
		r.header = append([]byte(nil), plain[castHeaderPrefixLen:]...)
		r.chunks = make([][]byte, count)
		r.received = 0
		if count == 0 {
			done := r.header
			r.reset()
			return done, droppedSeq, dropped
		}
		return nil, droppedSeq, dropped
	case 'C':
		if len(plain) < castChunkPrefixLen || !r.has {
			return nil, 0, false
		}
		seq := binary.BigEndian.Uint32(plain[1:5])
		idx := int(binary.BigEndian.Uint16(plain[5:7]))
		count := int(binary.BigEndian.Uint16(plain[7:9]))
		if seq != r.seq || count != r.count || idx >= count {
			return nil, 0, false
		}
		if r.chunks[idx] == nil {
			r.chunks[idx] = append([]byte(nil), plain[castChunkPrefixLen:]...)
			r.received++
		}
		if r.received < r.count {
			return nil, 0, false
		}
		size := len(r.header)
		for _, ch := range r.chunks {
			size += len(ch)
		}
		out := make([]byte, 0, size)
		out = append(out, r.header...)
		for _, ch := range r.chunks {
			out = append(out, ch...)
		}
		r.reset()
		return out, 0, false
	default:
		return nil, 0, false
	}
}

// castPendingFrame retains the latest datagram frame's plaintexts so the
// sender can retransmit individual missing chunks on RTX request.
// Nonces are derived from (seq, chunkIdx), so re-sealing a chunk yields
// the identical datagram and is always safe.
type castPendingFrame struct {
	seq         uint64
	headerPlain []byte
	chunks      [][]byte
}

// incomplete reports the missing chunk indices of the in-flight frame.
func (r *castReassembler) incomplete() (seq uint32, missing []int, ok bool) {
	if !r.has || r.received >= r.count {
		return 0, nil, false
	}
	for i, ch := range r.chunks {
		if ch == nil {
			missing = append(missing, i)
		}
	}
	return r.seq, missing, len(missing) > 0
}

// stampCastDatagram writes the sender's send timestamp (unix nano)
// into a packed datagram plaintext at its type's fixed offset. Called
// immediately before sealing/sending so the stamp reflects the true
// wire time (after pacing), including on RTX retransmission.
func stampCastDatagram(plain []byte, sentNS int64) {
	switch {
	case len(plain) >= castHeaderPrefixLen && plain[0] == 'H':
		binary.BigEndian.PutUint64(plain[castHeaderStampOff:castHeaderStampOff+castStampSize], uint64(sentNS))
	case len(plain) >= castChunkPrefixLen && plain[0] == 'C':
		binary.BigEndian.PutUint64(plain[castChunkStampOff:castChunkStampOff+castStampSize], uint64(sentNS))
	}
}

// castDatagramSendNS extracts the sender timestamp from a datagram
// plaintext. ok=false for malformed or unstamped (zero) packets.
func castDatagramSendNS(plain []byte) (int64, bool) {
	var off int
	switch {
	case len(plain) >= castHeaderPrefixLen && plain[0] == 'H':
		off = castHeaderStampOff
	case len(plain) >= castChunkPrefixLen && plain[0] == 'C':
		off = castChunkStampOff
	default:
		return 0, false
	}
	ns := int64(binary.BigEndian.Uint64(plain[off : off+castStampSize]))
	return ns, ns > 0
}
