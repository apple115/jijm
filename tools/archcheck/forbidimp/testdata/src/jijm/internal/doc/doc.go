package doc

import (
	_ "net/http" // want `forbidimp: L0:domain must not perform network I/O directly`
	_ "os/exec"  // want `forbidimp: L0:domain must not execute subprocesses directly`
)
