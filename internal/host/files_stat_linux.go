//go:build linux

package host

import (
	"os"
	"syscall"
)

func filesStatPath(_ string, info os.FileInfo) (filesStat, bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return filesStat{}, false
	}
	return filesStat{
		dev:     int64(st.Dev),
		ino:     int64(st.Ino),
		mtimeNS: st.Mtim.Sec*1e9 + st.Mtim.Nsec,
		ctimeNS: st.Ctim.Sec*1e9 + st.Ctim.Nsec,
		size:    info.Size(),
		uid:     st.Uid,
		nlink:   uint64(st.Nlink),
		mode:    uint32(st.Mode),
	}, true
}

func filesOwnedByCurrentUser(st filesStat) bool {
	return st.uid == uint32(os.Geteuid())
}
