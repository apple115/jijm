package remote

import (
	"jijm/internal/model"
)

const (
	SyncZstdMinBytes = model.SyncZstdMinBytes

	SyncZstdMaxCompressedBytes = model.SyncZstdMaxCompressedBytes

	SyncZstdMaxDecompressedBytes = model.SyncZstdMaxDecompressedBytes
)

var EncodeSyncMessagesZstd = model.EncodeSyncMessagesZstd

var DecodeSyncMessagesZstd = model.DecodeSyncMessagesZstd
