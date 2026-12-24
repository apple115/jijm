package doc

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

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

func NewHexID(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {

		return fmt.Sprintf("%0*x", 2*n, uint64(time.Now().UnixNano())&(uint64(1)<<(8*n)-1))
	}
	return hex.EncodeToString(b)
}

func CloneVV(v VV) VV {
	out := make(VV, len(v))
	for device, seq := range v {
		out[device] = seq
	}
	return out
}
