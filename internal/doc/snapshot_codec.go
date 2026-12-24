package doc

import (
	"bytes"
	"fmt"
	"sync"

	"github.com/klauspost/compress/zstd"
)

const (
	snapshotMagic       = "JIJMZ1\n"
	snapshotCompressMin = 32 << 10
)

var (
	snapshotOnce sync.Once
	snapshotEnc  *zstd.Encoder
	snapshotDec  *zstd.Decoder
	snapshotErr  error
)

func snapshotCodec() (*zstd.Encoder, *zstd.Decoder, error) {
	snapshotOnce.Do(func() {
		snapshotEnc, snapshotErr = zstd.NewWriter(nil, zstd.WithEncoderCRC(true))
		if snapshotErr != nil {
			return
		}
		snapshotDec, snapshotErr = zstd.NewReader(nil, zstd.WithDecoderMaxMemory(256<<20))
		if snapshotErr != nil {
			snapshotEnc.Close()
			snapshotEnc = nil
		}
	})
	return snapshotEnc, snapshotDec, snapshotErr
}

func encodeSnapshot(data []byte) ([]byte, error) {
	if len(data) < snapshotCompressMin && !bytes.HasPrefix(data, []byte(snapshotMagic)) {
		return data, nil
	}
	enc, _, err := snapshotCodec()
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(snapshotMagic)+len(data)/4)
	out = append(out, snapshotMagic...)
	return enc.EncodeAll(data, out), nil
}

func decodeSnapshot(data []byte) ([]byte, error) {
	if !bytes.HasPrefix(data, []byte(snapshotMagic)) {
		return data, nil
	}
	_, dec, err := snapshotCodec()
	if err != nil {
		return nil, err
	}
	plain, err := dec.DecodeAll(data[len(snapshotMagic):], nil)
	if err != nil {
		return nil, fmt.Errorf("doc: decompress snapshot: %w", err)
	}
	return plain, nil
}
