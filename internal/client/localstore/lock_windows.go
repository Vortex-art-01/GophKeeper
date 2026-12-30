package localstore

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// tryLock занимает файл и сообщает, удалось ли это. Если файл занят, не ждёт.
func tryLock(file *os.File) (bool, error) {
	const flags = windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY

	err := windows.LockFileEx(windows.Handle(file.Fd()), flags, 0, 1, 0, new(windows.Overlapped))
	if errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}

	return err == nil, err
}

// unlock освобождает файл. Когда файл закроют, Windows сделает это и сама, но не
// обещает, что сразу.
func unlock(file *os.File) {
	_ = windows.UnlockFileEx(windows.Handle(file.Fd()), 0, 1, 0, new(windows.Overlapped))
}
