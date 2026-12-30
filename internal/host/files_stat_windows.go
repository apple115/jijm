//go:build windows

package host

import (
	"os"

	"golang.org/x/sys/windows"
)

func filesStatPath(path string, info os.FileInfo) (filesStat, bool) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return filesStat{}, false
	}
	h, err := windows.CreateFile(
		p,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return filesStat{}, false
	}
	defer windows.CloseHandle(h)

	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		return filesStat{}, false
	}
	ino := (int64(fi.FileIndexHigh) << 32) | int64(fi.FileIndexLow)
	nlink := uint64(fi.NumberOfLinks)
	if nlink == 0 {
		nlink = 1
	}
	return filesStat{
		dev:     int64(fi.VolumeSerialNumber),
		ino:     ino,
		mtimeNS: fi.LastWriteTime.Nanoseconds(),
		ctimeNS: fi.CreationTime.Nanoseconds(),
		size:    info.Size(),
		uid:     0,
		nlink:   nlink,
		mode:    uint32(info.Mode()),
	}, true
}

func filesOwnedByCurrentUser(_ filesStat) bool {
	return true
}
