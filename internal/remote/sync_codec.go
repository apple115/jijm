package remote

import (
	"jijm/internal/model"
	"sync"

	"github.com/klauspost/compress/zstd"
)

const (
	SyncZstdMinBytes = model.SyncZstdMinBytes

	SyncZstdMaxCompressedBytes = model.SyncZstdMaxCompressedBytes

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
