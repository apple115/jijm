package hc

import "regexp"

// MaxNameLen is the longest terminal.run name hc accepts.
const MaxNameLen = 32

// idShape matches the addresses hc hands out (t7, t13k): a t, a non-zero
// counter and no vowels, so an address never reads as a word. hc rejects a
// name of this shape even when it is otherwise legal.
var idShape = regexp.MustCompile(`^t[1-9][0-9]*[0-9bcdfghjkmnpqrstvwxyz]*$`)

// ValidName reports whether name is one hc accepts for terminal.run: 1-32
// characters of a-z, 0-9, - and _, starting with a letter or a digit, and not
// shaped like a terminal address.
//
// A name shown to a person need not be legal here (「终端 1」 is not): a
// caller that keeps both must send the display name in its labels only and
// pass this check for the Run's own name.
func ValidName(name string) bool {
	if len(name) == 0 || len(name) > MaxNameLen {
		return false
	}
	for i := 0; i < len(name); i++ {
		switch c := name[i]; {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case (c == '-' || c == '_') && i > 0:
		default:
			return false
		}
	}
	return !idShape.MatchString(name)
}
