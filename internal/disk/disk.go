// Package disk reports free space of the file system holding a directory.
package disk

import (
	"os"
	"syscall"
)

type Usage struct {
	Path  string `json:"path"`
	Total uint64 `json:"total"`
	Free  uint64 `json:"free"` // available to unprivileged users
}

// Stat returns the usage of the file system containing dir, creating dir if needed.
func Stat(dir string) (Usage, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return Usage{}, err
	}
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return Usage{}, err
	}
	bs := uint64(st.Bsize)
	return Usage{Path: dir, Total: st.Blocks * bs, Free: st.Bavail * bs}, nil
}
