package fileio_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/iotest"

	"github.com/Vortex-art-01/GophKeeper/internal/client/fileio"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
)

func TestCreateAndRead(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	want := []byte{0, 1, 255}

	if err := fileio.Create(path, want); err != nil {
		t.Fatalf("Create() returned error: %v", err)
	}

	if got, err := fileio.Read(path); err != nil || !bytes.Equal(got, want) {
		t.Errorf("Read() = %v, %v; want %v", got, err, want)
	}

	if err := fileio.Create(path, []byte("other")); !errors.Is(err, fileio.ErrExists) {
		t.Errorf("Create() over an existing file = %v, want ErrExists", err)
	}

	if got, _ := os.ReadFile(path); !bytes.Equal(got, want) {
		t.Errorf("existing file was changed to %v", got)
	}

	if err := fileio.Create(filepath.Join(path, "child"), want); err == nil {
		t.Error("Create() inside a file succeeded")
	}
}

func TestReadErrors(t *testing.T) {
	if _, err := fileio.Read(filepath.Join(t.TempDir(), "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Read() of a missing file = %v, want os.ErrNotExist", err)
	}

	if content, err := fileio.ReadAll(bytes.NewReader(make([]byte, secret.MaxContentSize))); err != nil || len(content) != secret.MaxContentSize {
		t.Errorf("ReadAll() of the largest file = %d bytes, %v", len(content), err)
	}

	if _, err := fileio.ReadAll(bytes.NewReader(make([]byte, secret.MaxContentSize+1))); !errors.Is(err, secret.ErrTooLarge) {
		t.Errorf("ReadAll() of a huge file = %v, want ErrTooLarge", err)
	}

	if _, err := fileio.ReadAll(iotest.ErrReader(os.ErrClosed)); !errors.Is(err, os.ErrClosed) {
		t.Errorf("ReadAll() of a broken reader = %v, want os.ErrClosed", err)
	}
}
