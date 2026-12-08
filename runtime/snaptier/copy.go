package snaptier

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
)

// CopyAtomic copies src to dst durably: dst's directory entry appears only after the bytes are on disk. Returns the bytes copied.
func CopyAtomic(src, dst string) (int64, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, wrapCopy(src, err)
	}
	defer in.Close()

	tmp := filepath.Join(filepath.Dir(dst), "."+filepath.Base(dst)+".tmp")
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, wrapCopy(src, err)
	}

	n, err := io.CopyBuffer(out, in, make([]byte, 1<<20))
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp, dst)
	}
	if err != nil {
		os.Remove(tmp)
		return 0, wrapCopy(src, err)
	}

	dir, err := os.Open(filepath.Dir(dst))
	if err != nil {
		return n, wrapCopy(src, err)
	}
	if serr := dir.Sync(); serr != nil {
		dir.Close()
		return n, wrapCopy(src, serr)
	}
	if cerr := dir.Close(); cerr != nil {
		return n, wrapCopy(src, cerr)
	}
	return n, nil
}

func wrapCopy(src string, err error) error {
	return fmt.Errorf("snaptier: copy %s: %w", filepath.Base(src), err)
}
