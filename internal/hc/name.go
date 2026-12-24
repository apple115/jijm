package hc

import "jijm/internal/core"

// MaxNameLen is the longest terminal.run name hc accepts; defined in
// internal/core and aliased here.
const MaxNameLen = core.MaxNameLen

// ValidName reports whether name is legal for terminal.run; defined in
// internal/core and aliased here.
var ValidName = core.ValidName
