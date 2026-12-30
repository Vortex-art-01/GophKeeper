package tui

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"os/exec"
	"slices"
	"sync"
	"syscall"
	"testing"
	"unicode/utf16"
	"unsafe"

	xwindows "github.com/charmbracelet/x/windows"
	"golang.org/x/sys/windows"

	"github.com/Vortex-art-01/GophKeeper/internal/secret"
	"github.com/Vortex-art-01/GophKeeper/internal/server/servertest"
)

// keyEvent возвращает событие консоли: клавишу с кодом virtualKey нажали или
// отпустили. char — символ, который при этом появился, или его половина.
func keyEvent(down bool, virtualKey, char, repeat uint16) xwindows.InputRecord {
	record := xwindows.InputRecord{EventType: xwindows.KEY_EVENT}
	if down {
		record.Event[0] = 1
	}

	binary.LittleEndian.PutUint16(record.Event[4:], repeat)
	binary.LittleEndian.PutUint16(record.Event[6:], virtualKey)
	binary.LittleEndian.PutUint16(record.Event[10:], char)

	return record
}

// resizeEvent возвращает событие консоли: у окна изменился размер.
func resizeEvent(width, height uint16) xwindows.InputRecord {
	record := xwindows.InputRecord{EventType: xwindows.WINDOW_BUFFER_SIZE_EVENT}
	binary.LittleEndian.PutUint16(record.Event[0:], width)
	binary.LittleEndian.PutUint16(record.Event[2:], height)

	return record
}

// typed возвращает события, которыми консоль передаёт обычный ввод.
func typed(text string) []xwindows.InputRecord {
	var records []xwindows.InputRecord

	for _, char := range utf16.Encode([]rune(text)) {
		records = append(records, keyEvent(true, 0, char, 1), keyEvent(false, 0, char, 1))
	}

	return records
}

// missing возвращает события, которыми консоль передаёт символы, если в раскладке
// клавиатуры их нет: Alt нажимают, набирают код символа и отпускают Alt.
func missing(text string) []xwindows.InputRecord {
	var records []xwindows.InputRecord

	for _, char := range utf16.Encode([]rune(text)) {
		records = append(records,
			keyEvent(true, xwindows.VK_MENU, 0, 1),
			keyEvent(true, xwindows.VK_NUMPAD0, 0, 1), keyEvent(false, xwindows.VK_NUMPAD0, 0, 1),
			keyEvent(false, xwindows.VK_MENU, char, 1))
	}

	return records
}

func TestConsoleEvents(t *testing.T) {
	const half = 0xd83d // первая половина многих эмодзи

	tests := map[string]struct {
		records []xwindows.InputRecord
		want    string
	}{
		"обычные символы":         {typed("aЯ1 \r\x13"), "aЯ1 \r\x13"},
		"стрелка":                 {typed("\x1b[B"), "\x1b[B"},
		"символы не из раскладки": {missing("@№«»€"), "@№«»€"},
		"символы из двух половин": {slices.Concat(typed("😀"), missing("🔑")), "😀🔑"},
		"половина без пары":       {[]xwindows.InputRecord{keyEvent(true, 0, half, 1), keyEvent(true, 0, 'a', 1)}, "\ufffda"},
		"Alt без кода":            {[]xwindows.InputRecord{keyEvent(true, xwindows.VK_MENU, 0, 1), keyEvent(false, xwindows.VK_MENU, 0, 1)}, ""},
		"клавишу удерживают":      {[]xwindows.InputRecord{keyEvent(true, 0, 'x', 3), keyEvent(false, 0, 'x', 1)}, "xxx"},
		"новый размер окна":       {[]xwindows.InputRecord{resizeEvent(120, 40)}, "\x1b[8;40;120t"},
		"окно стало активным":     {[]xwindows.InputRecord{{EventType: xwindows.FOCUS_EVENT}}, ""},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var together, separately consoleInput

			together.decode(tt.records)

			for i := range tt.records {
				separately.decode(tt.records[i : i+1])
			}

			if got := together.text.String(); got != tt.want {
				t.Errorf("decode() = %q, want %q", got, tt.want)
			}

			if got := separately.text.String(); got != tt.want {
				t.Errorf("decode() of separate events = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestConsole проверяет интерфейс в настоящей консоли. У тестов её может не быть, а
// чужую трогать нельзя, поэтому тест запускает себя ещё раз в новой, скрытой.
func TestConsole(t *testing.T) {
	const child = "GOPHKEEPER_TEST_CONSOLE"

	if os.Getenv(child) == "" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestConsole$", "-test.timeout=1m")
		cmd.Env = append(os.Environ(), child+"=1")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}

		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("test in a new console failed: %v\n%s", err, out)
		}

		return
	}

	console, err := os.OpenFile("CONIN$", os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("failed to open console: %v", err)
	}

	os.Stdin = console
	if err := windows.SetStdHandle(windows.STD_INPUT_HANDLE, windows.Handle(console.Fd())); err != nil {
		t.Fatalf("SetStdHandle() returned error: %v", err)
	}

	initial := consoleMode(t, console)
	v := openVault(t, servertest.Start(t))

	// run показывает интерфейс и вызывает action, когда тот начнёт рисовать:
	// набранное раньше он отбрасывает.
	run := func(t *testing.T, action func(stop context.CancelFunc)) error {
		t.Helper()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		started := sync.OnceFunc(func() { go action(cancel) })
		output := writerFunc(func(p []byte) (int, error) {
			started()

			return len(p), nil
		})

		err := Run(ctx, v, Options{Offline: true, Output: output})

		if mode := consoleMode(t, console); mode != initial {
			t.Errorf("console mode after Run() = %#x, want %#x", mode, initial)
		}

		return err
	}

	t.Run("ввод", func(t *testing.T) {
		err := run(t, func(context.CancelFunc) {
			writeConsole(t, console, slices.Concat(
				typed("a\rПочта\talice"), missing("@"), typed("example.com\tпароль"), missing("#[]{}№«»🔑"), typed("\x13q"),
			))
		})
		if err != nil {
			t.Errorf("Run() returned error: %v", err)
		}

		want := &secret.Credentials{Login: "alice@example.com", Password: "пароль#[]{}№«»🔑"}
		if got := find(t, v, "Почта"); !got.Equal(secret.Secret{Name: "Почта", Payload: want}) {
			t.Errorf("stored record = %+v, want %+v", got.Payload, want)
		}
	})

	t.Run("отмена снаружи", func(t *testing.T) {
		err := run(t, func(stop context.CancelFunc) { stop() })
		if !errors.Is(err, context.Canceled) {
			t.Errorf("Run() = %v, want context.Canceled", err)
		}
	})
}

// writerFunc — вывод, который передаёт всё функции.
type writerFunc func(p []byte) (int, error)

// Write вызывает функцию.
func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// consoleMode возвращает режим консоли.
func consoleMode(t *testing.T, console *os.File) uint32 {
	t.Helper()

	var mode uint32
	if err := windows.GetConsoleMode(windows.Handle(console.Fd()), &mode); err != nil {
		t.Errorf("GetConsoleMode() returned error: %v", err)
	}

	return mode
}

// writeConsole передаёт консоли события, как будто их создал пользователь.
func writeConsole(t *testing.T, console *os.File, records []xwindows.InputRecord) {
	t.Helper()

	var written uint32

	write := windows.NewLazySystemDLL("kernel32.dll").NewProc("WriteConsoleInputW")
	if ok, _, err := write.Call(console.Fd(), uintptr(unsafe.Pointer(&records[0])), uintptr(len(records)),
		uintptr(unsafe.Pointer(&written))); ok == 0 || int(written) != len(records) {
		t.Errorf("WriteConsoleInput() wrote %d of %d events: %v", written, len(records), err)
	}
}
