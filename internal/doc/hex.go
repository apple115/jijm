package doc

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// IsHexID reports whether id is exactly n lowercase hex characters. It lives
// in the domain layer because the stores that own ids (blobs, sync vectors)
// validate them without going through the use case layer.
func IsHexID(id string, n int) bool {
	if len(id) != n {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// NewHexID returns n random bytes as 2n lowercase hex characters. The bytes
// come from crypto/rand, so the id is unique enough to name a document, a run
// or a device; it is a label value, never a secret.
func NewHexID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		// The fallback only needs to stay inside the length and alphabet.
		return fmt.Sprintf("%0*x", 2*n, uint64(time.Now().UnixNano())&(uint64(1)<<(8*n)-1))
	}
	return hex.EncodeToString(b)
}

// CloneVV copies a version vector. A caller that mutates a snapshot must not
// share its map with the document it came from.
func CloneVV(v VV) VV {
	out := make(VV, len(v))
	for device, seq := range v {
		out[device] = seq
	}
	return out
}
