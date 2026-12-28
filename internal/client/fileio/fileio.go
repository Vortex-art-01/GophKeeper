// Package fileio читает файлы, которые пользователь кладёт в хранилище, и
// сохраняет на диск те, что он из него достаёт.
package fileio

import (
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/Vortex-art-01/GophKeeper/internal/secret"
)

// ErrExists возвращается, если файл с таким именем уже есть.
var ErrExists = errors.New("файл уже существует")

// Read читает файл path. Если он не поместится в запись, возвращает
// [secret.ErrTooLarge], не загружая его в память целиком.
func Read(path string) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("не удалось открыть файл: %w", err)
	}
	defer file.Close()

	return ReadAll(file)
}

// ReadAll читает r до конца с тем же ограничением, что и [Read].
func ReadAll(r io.Reader) ([]byte, error) {
	content, err := io.ReadAll(io.LimitReader(r, secret.MaxContentSize+1))
	if err != nil {
		return nil, fmt.Errorf("не удалось прочитать данные: %w", err)
	}

	if len(content) > secret.MaxContentSize {
		return nil, secret.ErrTooLarge
	}

	return content, nil
}

// Create сохраняет content в новый файл, который может прочитать только его
// владелец. Существующий файл не перезаписывает, а возвращает [ErrExists].
func Create(path string, content []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return fmt.Errorf("%w: %s", ErrExists, path)
	}

	if err != nil {
		return fmt.Errorf("не удалось создать файл: %w", err)
	}

	_, err = file.Write(content)
	if err := errors.Join(err, file.Close()); err != nil {
		return fmt.Errorf("не удалось записать файл: %w", err)
	}

	return nil
}
