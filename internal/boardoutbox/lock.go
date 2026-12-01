package boardoutbox

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// ErrLocked means another syncer (plane-bridge, or a manual
// `jarvis-board outbox drain`) holds the outbox.
var ErrLocked = errors.New("boardoutbox: another syncer is draining this outbox")

// LockSyncer takes the outbox's exclusive syncer lock (flock on
// <dir>/syncer.lock, released by the kernel if the process dies), so two
// drainers can never send the same write twice. It does not wait: a held
// lock is ErrLocked.
func (o *Outbox) LockSyncer() (unlock func(), err error) {
	f, err := os.OpenFile(filepath.Join(o.dir, "syncer.lock"), os.O_CREATE|os.O_RDWR, 0o664)
	if err != nil {
		return nil, fmt.Errorf("boardoutbox: %w", err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, ErrLocked
		}
		return nil, fmt.Errorf("boardoutbox: lock: %w", err)
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		f.Close()
	}, nil
}
