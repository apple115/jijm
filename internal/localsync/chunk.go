package localsync

import (
	"errors"
	"fmt"
)

const MaxChunkSize = 512 * 1024

const (
	MaxTransferIDLen = 128

	MaxIncompleteTransfers = 8

	MaxBufferedBytes = 64 << 20
)

var ErrChunkLimit = errors.New("localsync: chunk limit exceeded")

var ErrChunkOrder = errors.New("localsync: chunk out of order")

func SplitChunks(transferID string, payload []byte) []Chunk {
	return splitChunks(transferID, payload, MaxChunkSize)
}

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

type Reassembler struct {
	transfers map[string]*transfer
	buffered  int
}

type transfer struct {
	next uint64
	data []byte
}

func (r *Reassembler) drop(id string) {
	tr := r.transfers[id]
	if tr == nil {
		return
	}
	r.buffered -= len(tr.data)
	delete(r.transfers, id)
}

func (r *Reassembler) Add(chunk Chunk) (payload []byte, complete bool, err error) {
	if chunk.TransferID == "" {
		return nil, false, errors.New("localsync: chunk missing transfer id")
	}
	if len(chunk.TransferID) > MaxTransferIDLen {
		return nil, false, fmt.Errorf("%w: transfer id is %d bytes, max %d",
			ErrChunkLimit, len(chunk.TransferID), MaxTransferIDLen)
	}
	if len(chunk.Data) > MaxChunkSize {
		r.drop(chunk.TransferID)
		return nil, false, fmt.Errorf("%w: chunk data is %d bytes, max %d",
			ErrChunkLimit, len(chunk.Data), MaxChunkSize)
	}
	if r.transfers == nil {
		r.transfers = make(map[string]*transfer)
	}
	tr := r.transfers[chunk.TransferID]
	if tr == nil {
		if chunk.Seq != 0 {
			return nil, false, fmt.Errorf("%w: first chunk has seq %d", ErrChunkOrder, chunk.Seq)
		}
		if len(r.transfers) >= MaxIncompleteTransfers {
			return nil, false, fmt.Errorf("%w: %d incomplete transfers, max %d",
				ErrChunkLimit, len(r.transfers), MaxIncompleteTransfers)
		}
		tr = &transfer{}
		r.transfers[chunk.TransferID] = tr
	}
	if chunk.Seq != tr.next {
		r.drop(chunk.TransferID)
		return nil, false, fmt.Errorf("%w: got seq %d, want %d", ErrChunkOrder, chunk.Seq, tr.next)
	}
	if r.buffered+len(chunk.Data) > MaxBufferedBytes {
		r.drop(chunk.TransferID)
		return nil, false, fmt.Errorf("%w: %d bytes buffered plus %d chunk bytes, max %d",
			ErrChunkLimit, r.buffered, len(chunk.Data), MaxBufferedBytes)
	}
	tr.data = append(tr.data, chunk.Data...)
	r.buffered += len(chunk.Data)
	tr.next++
	if !chunk.Final {
		return nil, false, nil
	}
	data := tr.data
	r.drop(chunk.TransferID)
	return data, true, nil
}
