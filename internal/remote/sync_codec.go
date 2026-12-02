package remote

import (
	"encoding/json"
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"

	"jijm/internal/localsync"
)

const (
	// SyncZstdMinBytes skips compression for tiny sync payloads where zstd
	// framing and base64 overhead outweigh any savings.
	SyncZstdMinBytes = 1024

	// SyncZstdMaxCompressedBytes bounds a single compressed sync payload so its
	// base64 encoding (~683 KiB) always fits comfortably under MaxFrameSize (1 MiB).
	SyncZstdMaxCompressedBytes = 512 << 10

	// SyncZstdMaxDecompressedBytes caps the decompressed JSON size of one sync
	// RPC payload so a malformed or hostile compressed frame cannot exhaust memory.
	SyncZstdMaxDecompressedBytes = 16 << 20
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

// EncodeSyncMessagesZstd marshals messages to JSON and compresses them with
// zstd when doing so shrinks the wire representation (accounting for base64
// expansion in JSON) and fits within SyncZstdMaxCompressedBytes.
func EncodeSyncMessagesZstd(messages []localsync.Message) ([]byte, bool, error) {
	if len(messages) == 0 {
		return nil, false, nil
	}
	raw, err := json.Marshal(messages)
	if err != nil {
		return nil, false, fmt.Errorf("remote: marshal sync messages: %w", err)
	}
	if len(raw) < SyncZstdMinBytes {
		return nil, false, nil
	}
	enc, _, err := syncZstdCodec()
	if err != nil {
		return nil, false, fmt.Errorf("remote: init sync zstd encoder: %w", err)
	}
	compressed := enc.EncodeAll(raw, make([]byte, 0, len(raw)/4))
	if len(compressed) > SyncZstdMaxCompressedBytes {
		return nil, false, nil
	}
	// encoding/json base64-encodes []byte (~4/3 expansion); only use zstd when
	// the base64 wire form is actually smaller than plain JSON.
	base64Len := ((len(compressed) + 2) / 3) * 4
	if base64Len >= len(raw) {
		return nil, false, nil
	}
	return compressed, true, nil
}

// DecodeSyncMessagesZstd decompresses a zstd-encoded sync message batch and
// unmarshals it into localsync.Message frames.
func DecodeSyncMessagesZstd(compressed []byte) ([]localsync.Message, error) {
	if len(compressed) == 0 {
		return []localsync.Message{}, nil
	}
	if len(compressed) > MaxFrameSize {
		return nil, fmt.Errorf("remote: compressed sync payload is %d bytes, max %d", len(compressed), MaxFrameSize)
	}
	_, dec, err := syncZstdCodec()
	if err != nil {
		return nil, fmt.Errorf("remote: init sync zstd decoder: %w", err)
	}
	plain, err := dec.DecodeAll(compressed, nil)
	if err != nil {
		return nil, fmt.Errorf("remote: decompress sync messages: %w", err)
	}
	if len(plain) > SyncZstdMaxDecompressedBytes {
		return nil, fmt.Errorf("remote: decompressed sync payload is %d bytes, max %d", len(plain), SyncZstdMaxDecompressedBytes)
	}
	var messages []localsync.Message
	if err := json.Unmarshal(plain, &messages); err != nil {
		return nil, fmt.Errorf("remote: decode decompressed sync messages: %w", err)
	}
	if messages == nil {
		messages = []localsync.Message{}
	}
	return messages, nil
}
