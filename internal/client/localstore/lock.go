package localstore

import (
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// lockName — имя файла блокировки в каталоге данных клиента.
const lockName = "vault.lock"

// lockPause — пауза между попытками занять файл блокировки.
const lockPause = 50 * time.Millisecond

// exclusively выполняет fn, пока никто другой не может ни изменить данные, ни
// удалить их.
//
// Блокировка самого файла с данными для этого не годится. Windows не удаляет
// открытый файл, поэтому между проверкой и удалением её пришлось бы отпустить. А в
// Linux и macOS она исчезает вместе с файлом: процесс, который её дождался, записал
// бы изменения в уже удалённый файл. Поэтому файл блокировки отдельный, пустой, и
// его никогда не удаляют.
func (s *Store) exclusively(fn func() error) error {
	file, err := os.OpenFile(filepath.Join(filepath.Dir(s.path), lockName), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return fmt.Errorf("не удалось открыть файл блокировки: %w", err)
	}
	defer file.Close()

	if err := lock(file, s.timeout); err != nil {
		return err
	}
	defer unlock(file)

	return fn()
}

// lock занимает файл. Если его не освободили за время timeout, возвращает
// [ErrBusy].
func lock(file *os.File, timeout time.Duration) error {
	for deadline := time.Now().Add(timeout); ; time.Sleep(lockPause) {
		locked, err := tryLock(file)

		switch {
		case err != nil:
			return fmt.Errorf("не удалось занять файл блокировки: %w", err)
		case locked:
			return nil
		case time.Now().After(deadline):
			return ErrBusy
		}
	}
}
