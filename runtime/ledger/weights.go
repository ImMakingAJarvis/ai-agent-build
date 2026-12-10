package ledger

import (
	"os"

	"golang.org/x/sys/unix"
)

// fadvDontNeed is POSIX_FADV_DONTNEED (uapi/linux/fadvise.h): the OS may
// discard the range's pages from the page cache. Local copy: Go 1.26's
// syscall package no longer defines the POSIX_FADV_* constants.
const fadvDontNeed = 4

// Forget drops the page-cache pages of path with fadvise
// POSIX_FADV_DONTNEED so the OS can reclaim them; it never touches the
// file itself. It returns the file size (the bytes the kernel may free)
// and an error if the file cannot be opened.
func Forget(path string) (int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	if err := unix.Fadvise(int(f.Fd()), 0, info.Size(), fadvDontNeed); err != nil {
		return 0, err
	}
	return info.Size(), nil
}
