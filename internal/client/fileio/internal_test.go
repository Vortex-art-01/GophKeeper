package fileio

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

// TestCreateRemovesIncompleteFile проверяет, что оборвавшаяся запись не оставляет
// файла и её можно повторить.
func TestCreateRemovesIncompleteFile(t *testing.T) {
	errFull := errors.New("disk is full")

	tests := []struct {
		name  string
		write func(w io.Writer) error
		want  error
	}{
		{
			name: "записана только часть",
			write: func(w io.Writer) error {
				_, err := io.WriteString(w, "нача")

				return errors.Join(err, errFull)
			},
			want: errFull,
		},
		{
			name: "файл не удалось закрыть",
			write: func(w io.Writer) error {
				_, err := io.WriteString(w, "начало")

				return errors.Join(err, w.(io.Closer).Close())
			},
			want: os.ErrClosed,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "file")

			if err := create(path, tt.write); !errors.Is(err, tt.want) {
				t.Errorf("create() = %v, want %v", err, tt.want)
			}

			if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("incomplete file was left, Stat() = %v", err)
			}

			if err := Create(path, []byte("начало и конец")); err != nil {
				t.Errorf("repeated Create() returned error: %v", err)
			}
		})
	}
}
