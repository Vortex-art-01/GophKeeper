//go:build !windows

package tui

import (
	"io"
	"os"
)

// terminalInput возвращает ввод с терминала и функцию, которую нужно вызвать, когда
// он больше не нужен. В Linux и macOS режим терминала меняет и восстанавливает сама
// Bubble Tea.
func terminalInput() (io.Reader, func(), error) {
	return os.Stdin, func() {}, nil
}
