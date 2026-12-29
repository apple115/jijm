package remotedesktop

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"unsafe"
)

const (
	shmMagic      uint32 = 0x4A524450 // "JRDP"
	shmVersion    uint32 = 1
	shmHeaderSize        = 64
	shmDefaultMaxW       = 3840
	shmDefaultMaxH       = 2160
)

// Shared memory layout (little-endian, 64-byte aligned header):
//   0..4   magic       uint32
//   4..8   version     uint32
//   8..12  width       uint32
//   12..16 height      uint32
//   16..20 stride      uint32
//   20..24 front_idx   uint32 (0 or 1, atomic)
//   24..32 frame_seq   uint64 (atomic, release-stored after pixel write)
//   32..36 dirty_x     uint32
//   36..40 dirty_y     uint32
//   40..44 dirty_w     uint32
//   44..48 dirty_h     uint32
//   48..52 slot_bytes  uint32 (size of each BGRA frame slot)
//   52..64 reserved
//   64..64+slot_bytes                slot 0 (BGRA8888)
//   64+slot_bytes..64+2*slot_bytes   slot 1 (BGRA8888)
type ShmBuffer struct {
	path      string
	file      *os.File
	data      []byte
	slotBytes int
}

type ShmHeader struct {
	Width     int
	Height    int
	Stride    int
	FrontIdx  int
	FrameSeq  uint64
	Dirty     DirtyRect
	SlotBytes int
}

func CreateShmBuffer(maxW, maxH int) (*ShmBuffer, error) {
	if maxW <= 0 {
		maxW = shmDefaultMaxW
	}
	if maxH <= 0 {
		maxH = shmDefaultMaxH
	}
	slotBytes := maxW * maxH * 4
	totalBytes := shmHeaderSize + slotBytes*2

	f, err := os.CreateTemp("", "jijm-rdp-*.shm")
	if err != nil {
		return nil, fmt.Errorf("create shm file: %w", err)
	}
	path := f.Name()
	if err := f.Chmod(0o600); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("chmod shm file: %w", err)
	}
	if err := f.Truncate(int64(totalBytes)); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, fmt.Errorf("truncate shm file: %w", err)
	}
	data, err := mmapFile(f, totalBytes)
	if err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return nil, err
	}

	binary.LittleEndian.PutUint32(data[0:4], shmMagic)
	binary.LittleEndian.PutUint32(data[4:8], shmVersion)
	binary.LittleEndian.PutUint32(data[48:52], uint32(slotBytes))

	return &ShmBuffer{
		path:      path,
		file:      f,
		data:      data,
		slotBytes: slotBytes,
	}, nil
}

func (s *ShmBuffer) Path() string {
	if s == nil {
		return ""
	}
	return s.path
}

func (s *ShmBuffer) SlotBytes() int {
	if s == nil {
		return 0
	}
	return s.slotBytes
}

func (s *ShmBuffer) ReadHeader() (ShmHeader, error) {
	if s == nil || len(s.data) < shmHeaderSize {
		return ShmHeader{}, errors.New("shm buffer closed")
	}
	// Acquire load on frame_seq first so preceding pixel/header writes are visible.
	seqPtr := (*uint64)(unsafe.Pointer(&s.data[24]))
	seq := atomic.LoadUint64(seqPtr)

	magic := binary.LittleEndian.Uint32(s.data[0:4])
	ver := binary.LittleEndian.Uint32(s.data[4:8])
	if magic != shmMagic || ver != shmVersion {
		return ShmHeader{}, fmt.Errorf("invalid shm header magic=0x%x ver=%d", magic, ver)
	}
	frontPtr := (*uint32)(unsafe.Pointer(&s.data[20]))
	front := int(atomic.LoadUint32(frontPtr)) & 1
	return ShmHeader{
		Width:    int(binary.LittleEndian.Uint32(s.data[8:12])),
		Height:   int(binary.LittleEndian.Uint32(s.data[12:16])),
		Stride:   int(binary.LittleEndian.Uint32(s.data[16:20])),
		FrontIdx: front,
		FrameSeq: seq,
		Dirty: DirtyRect{
			X: int(binary.LittleEndian.Uint32(s.data[32:36])),
			Y: int(binary.LittleEndian.Uint32(s.data[36:40])),
			W: int(binary.LittleEndian.Uint32(s.data[40:44])),
			H: int(binary.LittleEndian.Uint32(s.data[44:48])),
		},
		SlotBytes: int(binary.LittleEndian.Uint32(s.data[48:52])),
	}, nil
}

// FrontPixels returns a zero-copy slice view into the currently published slot.
func (s *ShmBuffer) FrontPixels() ([]byte, ShmHeader, error) {
	hdr, err := s.ReadHeader()
	if err != nil {
		return nil, ShmHeader{}, err
	}
	if hdr.Width <= 0 || hdr.Height <= 0 || hdr.Stride < hdr.Width*4 {
		return nil, hdr, errors.New("shm frame dimensions not initialized")
	}
	need := hdr.Stride * hdr.Height
	if need > s.slotBytes {
		return nil, hdr, errors.New("shm frame exceeds slot capacity")
	}
	off := shmHeaderSize + hdr.FrontIdx*s.slotBytes
	return s.data[off : off+need], hdr, nil
}

// WriteFrame writes a BGRA frame into the inactive slot and atomically publishes it.
// Used by tests and in-process producers.
func (s *ShmBuffer) WriteFrame(bgra []byte, w, h, stride int, dirty DirtyRect) error {
	if s == nil || len(s.data) < shmHeaderSize {
		return errors.New("shm buffer closed")
	}
	need := stride * h
	if w <= 0 || h <= 0 || stride < w*4 || need > s.slotBytes || len(bgra) < need {
		return errors.New("invalid frame bounds for shm")
	}
	frontPtr := (*uint32)(unsafe.Pointer(&s.data[20]))
	nextIdx := (atomic.LoadUint32(frontPtr) + 1) & 1
	off := shmHeaderSize + int(nextIdx)*s.slotBytes
	copy(s.data[off:off+need], bgra[:need])

	dirty = dirty.Clamp(w, h)
	binary.LittleEndian.PutUint32(s.data[8:12], uint32(w))
	binary.LittleEndian.PutUint32(s.data[12:16], uint32(h))
	binary.LittleEndian.PutUint32(s.data[16:20], uint32(stride))
	binary.LittleEndian.PutUint32(s.data[32:36], uint32(dirty.X))
	binary.LittleEndian.PutUint32(s.data[36:40], uint32(dirty.Y))
	binary.LittleEndian.PutUint32(s.data[40:44], uint32(dirty.W))
	binary.LittleEndian.PutUint32(s.data[44:48], uint32(dirty.H))
	atomic.StoreUint32(frontPtr, nextIdx)
	seqPtr := (*uint64)(unsafe.Pointer(&s.data[24]))
	atomic.AddUint64(seqPtr, 1)
	return nil
}

func (s *ShmBuffer) Close() error {
	if s == nil {
		return nil
	}
	var firstErr error
	if s.data != nil {
		if err := munmapFile(s.data); err != nil {
			firstErr = err
		}
		s.data = nil
	}
	if s.file != nil {
		if err := s.file.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
		s.file = nil
	}
	if s.path != "" {
		_ = os.Remove(s.path)
		s.path = ""
	}
	return firstErr
}
