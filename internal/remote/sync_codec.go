package remote

import (
	"jijm/internal/model"
	"sync"

	"github.com/klauspost/compress/zstd"
)

const (
	// SyncZstdMinBytes skips compression for tiny sync payloads where zstd
	// framing and base64 overhead outweigh any savings.
	SyncZstdMinBytes = model.SyncZstdMinBytes

	// SyncZstdMaxCompressedBytes bounds a single compressed sync payload so its
	// base64 encoding (~683 KiB) always fits comfortably under MaxFrameSize (1 MiB).
	SyncZstdMaxCompressedBytes = model.SyncZstdMaxCompressedBytes

	// SyncZstdMaxDecompressedBytes caps the decompressed JSON size of one sync
	// RPC payload so a malformed or hostile compressed frame cannot exhaust memory.
	SyncZstdMaxDecompressedBytes = model.SyncZstdMaxDecompressedBytes
)

var (
	syncZstdOnce sync.Once
	syncZstdEnc  *zstd.Encoder
	syncZstdDec  *zstd.Decoder
	syncZstdErr  error
)

func syncZstdCodec() (*zstd.Encoder, *zstd.Decoder, error) {
	syncZstdOnce.Do(func() {
		syncZstdEnc, syncZstdErr = zstd.NewWriter(nil,
			zstd.WithEncoderLevel(zstd.SpeedDefault),
			zstd.WithEncoderCRC(true),
		)
		if syncZstdErr != nil {
			return
		}
		syncZstdDec, syncZstdErr = zstd.NewReader(nil,
			zstd.WithDecoderMaxMemory(SyncZstdMaxDecompressedBytes),
		)
		if syncZstdErr != nil {
			syncZstdEnc.Close()
			syncZstdEnc = nil
		}
	})
	return syncZstdEnc, syncZstdDec, syncZstdErr
}

var EncodeSyncMessagesZstd = model.EncodeSyncMessagesZstd

var DecodeSyncMessagesZstd = model.DecodeSyncMessagesZstd
