package core

import "jijm/internal/doc"

func IsHexID(id string, n int) bool { return doc.IsHexID(id, n) }

func NewHexID(n int) string { return doc.NewHexID(n) }

func CloneVV(v doc.VV) doc.VV { return doc.CloneVV(v) }
