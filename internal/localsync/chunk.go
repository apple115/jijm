package localsync

import (
	"errors"
	"fmt"
)

// MaxChunkSize is the largest payload carried by one sync.chunk frame.
const MaxChunkSize = 512 * 1024

// Limits on what one Reassembler holds at once. A paired device controls every
// frame it sends, and the engine keeps its reassembler for the life of the
// process, so these caps keep a hostile or broken peer from growing host
// memory without bound.
const (
	// MaxTransferIDLen is the longest accepted transfer id. Generated ids are
	// 32 hex characters; 128 leaves room and still bounds the map keys.
	MaxTransferIDLen = 128

	// MaxIncompleteTransfers is the number of partially received transfers one
	// Reassembler buffers at once. The sync protocol sends one page at a time,
	// so a handful covers reordered replies without leaving room to spray ids.
	MaxIncompleteTransfers = 8

	// MaxBufferedBytes is the total payload held across all incomplete
	// transfers. It matches the 64 MiB sync reply page cap, so a legitimate
	// page always fits.
	MaxBufferedBytes = 64 << 20
)

// ErrChunkLimit reports that a chunk or its transfer exceeded a reassembler
// cap. Only the offending transfer is dropped, so transfers already in flight
// still complete.
var ErrChunkLimit = errors.New("localsync: chunk limit exceeded")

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
//
// The engine keeps one Reassembler for the life of the process and every
// chunk it sees comes from a paired device, so Add enforces the caps declared
// above: an id of at most MaxTransferIDLen bytes, chunk data of at most
// MaxChunkSize bytes, at most MaxIncompleteTransfers concurrent transfers and
// at most MaxBufferedBytes of payload buffered at once. Exceeding any cap
// returns an error wrapping ErrChunkLimit and drops only the offending
// transfer, so healthy transfers keep working. Without these bounds a peer
// could grow host memory without limit by sending many transfers, huge
// chunks, or long-lived transfers that never finish.
type Reassembler struct {
	transfers map[string]*transfer
	buffered  int
}

type transfer struct {
	next uint64
	data []byte
}

// drop discards one transfer and releases its share of the byte budget.
func (r *Reassembler) drop(id string) {
	tr := r.transfers[id]
	if tr == nil {
		return
	}
	r.buffered -= len(tr.data)
	delete(r.transfers, id)
}

// Add consumes one chunk. It reports complete when the final chunk of the
// transfer has been appended. An out-of-order or duplicate chunk returns an
// error wrapping ErrChunkOrder and drops the transfer. A chunk or transfer
// over one of the caps returns an error wrapping ErrChunkLimit.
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
