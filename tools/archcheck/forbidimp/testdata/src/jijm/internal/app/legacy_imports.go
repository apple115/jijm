package app

import (
	_ "net/http" // want `forbidimp: internal/app must not import net/http directly`
	_ "os/exec"  // want `forbidimp: internal/app must not import os/exec directly`
	_ "unsafe"   // want `forbidimp: internal/app must not use unsafe or purego FFI directly`
)
