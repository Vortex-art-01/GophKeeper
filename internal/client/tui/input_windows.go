package tui

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/charmbracelet/x/ansi"
	xwindows "github.com/charmbracelet/x/windows"
	"golang.org/x/sys/windows"
)

// consoleInput читает клавиатуру из консоли Windows.
//
// Bubble Tea умеет это и сама, но теряет символы, которых нет в текущей раскладке,
// например «@» при русской. Системная консоль изображает для них набор кода с нажатым
// Alt, и символ появляется, только когда Alt отпускают, а библиотека отпускание клавиш
// пропускает. В скрытом поле пользователь не заметил бы, что пароль искажён.
type consoleInput struct {
	console windows.Handle
	mode    uint32         // режим консоли до запуска интерфейса
	stop    windows.Handle // событие, которое прерывает ожидание ввода

	mu     sync.Mutex // занят, пока выполняется Read
	closed bool
	chars  []uint16     // прочитано из консоли, но ещё не переведено в UTF-8
	text   bytes.Buffer // готово, но ещё не отдано
}

// terminalInput готовит консоль к работе интерфейса. Возвращает ввод с клавиатуры и
// функцию, которая прекращает чтение и восстанавливает прежний режим консоли.
func terminalInput() (io.Reader, func(), error) {
	c := &consoleInput{console: windows.Handle(os.Stdin.Fd())}

	if err := windows.GetConsoleMode(c.console, &c.mode); err != nil {
		return nil, nil, err
	}

	var err error
	if c.stop, err = windows.CreateEvent(nil, 1, 0, nil); err != nil {
		return nil, nil, err
	}

	err = errors.Join(
		// Набранное до запуска предназначалось не интерфейсу.
		xwindows.FlushConsoleInputBuffer(c.console),
		windows.SetConsoleMode(c.console,
			windows.ENABLE_VIRTUAL_TERMINAL_INPUT|windows.ENABLE_WINDOW_INPUT|windows.ENABLE_EXTENDED_FLAGS),
	)
	if err != nil {
		c.close()

		return nil, nil, err
	}

	return c, c.close, nil
}

// close прерывает чтение и восстанавливает режим консоли. Об ошибках не сообщает:
// исправить их пользователь не может.
func (c *consoleInput) close() {
	_ = windows.SetEvent(c.stop)

	c.mu.Lock()
	defer c.mu.Unlock()

	c.closed = true

	// Непрочитанный остаток, например вставленного текста, не должен попасть в
	// командную строку и её историю.
	_ = xwindows.FlushConsoleInputBuffer(c.console)
	_ = windows.SetConsoleMode(c.console, c.mode)
	_ = windows.CloseHandle(c.stop)
}

// Read ждёт ввода и возвращает его так же, как терминалы Linux и macOS: текст в
// UTF-8, а остальные клавиши — управляющими последовательностями. После close
// возвращает [io.EOF].
func (c *consoleInput) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for c.text.Len() == 0 {
		records, err := c.receive()
		if err != nil {
			return 0, err
		}

		c.decode(records)
	}

	return c.text.Read(p)
}

// receive ждёт событий консоли и возвращает их.
func (c *consoleInput) receive() ([]xwindows.InputRecord, error) {
	const (
		maxRecords = 1024
		pause      = 10 * time.Millisecond
	)

	if c.closed {
		return nil, io.EOF
	}

	object, err := windows.WaitForMultipleObjects([]windows.Handle{c.stop, c.console}, false, windows.INFINITE)

	switch {
	case err != nil:
		return nil, fmt.Errorf("не удалось дождаться ввода: %w", err)
	case object == windows.WAIT_OBJECT_0:
		return nil, io.EOF
	}

	var count uint32
	if err := xwindows.GetNumberOfConsoleInputEvents(c.console, &count); err != nil {
		return nil, fmt.Errorf("не удалось прочитать консоль: %w", err)
	}

	// Иногда консоль сообщает о вводе, которого нет.
	if count == 0 {
		time.Sleep(pause)

		return nil, nil
	}

	records := make([]xwindows.InputRecord, min(count, maxRecords))
	if err := xwindows.ReadConsoleInput(c.console, &records[0], uint32(len(records)), &count); err != nil {
		return nil, fmt.Errorf("не удалось прочитать консоль: %w", err)
	}

	return records[:count], nil
}

// decode добавляет к text то, что означают события консоли.
func (c *consoleInput) decode(records []xwindows.InputRecord) {
	for _, record := range records {
		switch record.EventType {
		case xwindows.KEY_EVENT:
			key := record.KeyEvent()

			// Обычный символ приходит, когда клавишу нажимают, а при отпускании
			// повторяется. С Alt наоборот: символ, набранный кодом, приходит один
			// раз — при отпускании.
			if key.Char == 0 || !key.KeyDown && key.VirtualKeyCode != xwindows.VK_MENU {
				continue
			}

			for range max(key.RepeatCount, 1) {
				c.chars = append(c.chars, uint16(key.Char))
			}
		case xwindows.WINDOW_BUFFER_SIZE_EVENT:
			const reportSize = 8

			size := record.WindowBufferSizeEvent().Size
			c.chars = append(c.chars, utf16.Encode([]rune(ansi.WindowOp(reportSize, int(size.Y), int(size.X))))...)
		}
	}

	// Символы вроде эмодзи приходят двумя половинами, и второй может ещё не быть.
	const secondHalf = 0xdc00 // с этого кода начинаются вторые половины

	ready := len(c.chars)
	if ready > 0 && utf16.IsSurrogate(rune(c.chars[ready-1])) && c.chars[ready-1] < secondHalf {
		ready--
	}

	c.text.WriteString(string(utf16.Decode(c.chars[:ready])))
	c.chars = append(c.chars[:0], c.chars[ready:]...)
}
