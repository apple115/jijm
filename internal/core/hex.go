package core

import "jijm/internal/doc"

// IsHexID reports whether id is exactly n lowercase hex characters. Every id
// in the tree is a fixed-length hex label: a chat or bot id is 8, a local or
// device id 16, a blob id the 64 of a SHA-256. The check itself lives in the
// domain layer so the stores can use it without depending on this package.
func IsHexID(id string, n int) bool { return doc.IsHexID(id, n) }

// NewHexID returns n random bytes as 2n lowercase hex characters.
func NewHexID(n int) string { return doc.NewHexID(n) }

// CloneVV copies a version vector.
func CloneVV(v doc.VV) doc.VV { return doc.CloneVV(v) }
