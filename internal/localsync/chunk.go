package localsync

import (
	"errors"
	"fmt"
)

// MaxChunkSize is the largest payload carried by one sync.chunk frame.
const MaxChunkSize = 512 * 1024

// ErrChunkOrder reports a missing, duplicated or reordered chunk. A transfer
// that fails is dropped; the caller restarts from the version vector rather
// than resuming a half transfer.
var ErrChunkOrder = errors.New("localsync: chunk out of order")

// SplitChunks splits payload into chunks of at most MaxChunkSize bytes. Seq
// starts at zero and Final is set only on the last chunk. An empty payload
// produces one empty final chunk.
func SplitChunks(transferID string, payload []byte) []Chunk {
	return splitChunks(transferID, payload, MaxChunkSize)
}

// splitChunks is SplitChunks with a caller-chosen size, used when a pull
// asks for a smaller transfer than the protocol maximum.
func splitChunks(transferID string, payload []byte, size int) []Chunk {
	if len(payload) == 0 {
		return []Chunk{{TransferID: transferID, Seq: 0, Final: true}}
	}
	chunks := make([]Chunk, 0, (len(payload)+size-1)/size)
	var seq uint64
	for offset := 0; offset < len(payload); offset += size {
		end := offset + size
		if end > len(payload) {
			end = len(payload)
		}
		chunks = append(chunks, Chunk{
			TransferID: transferID,
			Seq:        seq,
			Final:      end == len(payload),
			Data:       append([]byte(nil), payload[offset:end]...),
		})
		seq++
	}
	return chunks
}

// Reassembler collects chunks for one or more transfers. Add accepts chunks
// in order and returns the payload once the final chunk arrives. It is not
// safe for concurrent use.
type Reassembler struct {
	transfers map[string]*transfer
}

type transfer struct {
	next uint64
	data []byte
}

// Add consumes one chunk. It reports complete when the final chunk of the
// transfer has been appended. An out-of-order or duplicate chunk returns an
// error wrapping ErrChunkOrder and drops the transfer.
func (r *Reassembler) Add(chunk Chunk) (payload []byte, complete bool, err error) {
	if chunk.TransferID == "" {
		return nil, false, errors.New("localsync: chunk missing transfer id")
	}
	if r.transfers == nil {
		r.transfers = make(map[string]*transfer)
	}
	tr := r.transfers[chunk.TransferID]
	if tr == nil {
		if chunk.Seq != 0 {
			return nil, false, fmt.Errorf("%w: first chunk has seq %d", ErrChunkOrder, chunk.Seq)
		}
		tr = &transfer{}
		r.transfers[chunk.TransferID] = tr
	}
	if chunk.Seq != tr.next {
		delete(r.transfers, chunk.TransferID)
		return nil, false, fmt.Errorf("%w: got seq %d, want %d", ErrChunkOrder, chunk.Seq, tr.next)
	}
	tr.data = append(tr.data, chunk.Data...)
	tr.next++
	if !chunk.Final {
		return nil, false, nil
	}
	data := tr.data
	delete(r.transfers, chunk.TransferID)
	return data, true, nil
}
