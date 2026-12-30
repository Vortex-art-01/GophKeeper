//go:build !windows

package localstore

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

// tryLock занимает файл и сообщает, удалось ли это. Если файл занят, не ждёт.
func tryLock(file *os.File) (bool, error) {
	err := unix.Flock(int(file.Fd()), unix.LOCK_EX|unix.LOCK_NB)
	if errors.Is(err, unix.EWOULDBLOCK) {
		return false, nil
	}

	return err == nil, err
}

// unlock освобождает файл.
func unlock(file *os.File) {
	_ = unix.Flock(int(file.Fd()), unix.LOCK_UN)
}
