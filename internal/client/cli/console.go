package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/Vortex-art-01/GophKeeper/internal/client/fileio"
)

// errNotConfirmed возвращается, если пользователь не подтвердил удаление.
var errNotConfirmed = errors.New("удаление не подтверждено; чтобы удалить без вопроса, укажите --yes")

// console — ввод и вывод команды.
type console struct {
	in  *bufio.Reader
	out io.Writer
	err io.Writer

	// readHidden читает строку с терминала, не показывая её на экране. Если ввод
	// идёт не с терминала, равно nil.
	readHidden func(ctx context.Context) ([]byte, error)
}

// newConsole возвращает ввод и вывод команды cmd.
func newConsole(cmd *cobra.Command) *console {
	in := cmd.InOrStdin()
	c := &console{
		in:  bufio.NewReader(&input{ctx: cmd.Context(), source: in}),
		out: cmd.OutOrStdout(),
		err: cmd.ErrOrStderr(),
	}

	if file, ok := in.(*os.File); ok && term.IsTerminal(int(file.Fd())) {
		c.readHidden = func(ctx context.Context) ([]byte, error) { return readPassword(ctx, int(file.Fd())) }
	}

	return c
}

// interactive сообщает, что на вопросы отвечает человек, а не скрипт.
func (c *console) interactive() bool {
	return c.readHidden != nil
}

// note печатает пояснение.
func (c *console) note(text string) {
	fmt.Fprintln(c.err, text)
}

// warn печатает предупреждение.
func (c *console) warn(text string) {
	c.note("Внимание: " + text)
}

// warnAll печатает несколько предупреждений.
func (c *console) warnAll(texts []string) {
	for _, text := range texts {
		c.warn(text)
	}
}

// ask задаёт вопрос и читает ответ в одну строку.
func (c *console) ask(ctx context.Context, question string) (string, error) {
	c.prompt(question)

	line, err := wait(ctx, func() (string, error) { return c.in.ReadString('\n') })
	if err != nil && (!errors.Is(err, io.EOF) || line == "") {
		return "", noAnswer(question, err)
	}

	return strings.TrimRight(line, "\r\n"), nil
}

// askHidden задаёт вопрос и читает ответ, не показывая его на экране.
func (c *console) askHidden(ctx context.Context, question string) ([]byte, error) {
	if !c.interactive() {
		answer, err := c.ask(ctx, question)

		return []byte(answer), err
	}

	c.prompt(question)
	answer, err := c.readHidden(ctx)
	fmt.Fprintln(c.err) // перевод строки, который ввёл пользователь, тоже не виден

	// Недописанный пароль при скрытом вводе не отличить от готового.
	if interrupted(ctx) {
		return nil, ctx.Err()
	}

	if err != nil {
		return nil, noAnswer(question, err)
	}

	return answer, nil
}

// askText читает текст из нескольких строк — всё, что осталось во вводе.
func (c *console) askText(ctx context.Context, question string) (string, error) {
	c.prompt(question + ", в конце нажмите " + endOfInputKeys + "\n")

	raw, err := wait(ctx, func() ([]byte, error) { return fileio.ReadAll(c.in) })
	if err != nil {
		return "", noAnswer(question, err)
	}

	return strings.TrimSuffix(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n"), nil
}

// confirm просит подтвердить удаление. Если пользователь не согласился или
// спросить некого, возвращает [errNotConfirmed].
func (c *console) confirm(ctx context.Context, question string) error {
	if !c.interactive() {
		return errNotConfirmed
	}

	answer, err := c.ask(ctx, question+" [y/N]")
	if err != nil {
		return err
	}

	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes", "д", "да":
		return nil
	default:
		return errNotConfirmed
	}
}

// readFile читает файл. Вместо имени можно указать «-», тогда содержимое берётся
// из стандартного ввода.
func (c *console) readFile(ctx context.Context, path string) ([]byte, error) {
	return wait(ctx, func() ([]byte, error) {
		if path == "-" {
			return fileio.ReadAll(c.in)
		}

		return fileio.Read(path)
	})
}

// prompt печатает вопрос. Скрипту вопросы не нужны.
func (c *console) prompt(question string) {
	switch {
	case !c.interactive():
	case strings.HasSuffix(question, "\n"):
		fmt.Fprint(c.err, question)
	default:
		fmt.Fprint(c.err, question+": ")
	}
}

// input — ввод команды. Он отличает конец ввода от прерывания программы.
//
// По Ctrl+C ввод может закончиться раньше, чем придёт сигнал: консоль Windows сразу
// обрывает чтение, а в конвейере завершается и программа, которая передаёт данные.
// Без проверки недописанный текст сохранился бы как готовый.
type input struct {
	ctx    context.Context
	source io.Reader
}

// Read читает из источника, а в конце ввода проверяет, не прервана ли программа.
func (in *input) Read(p []byte) (int, error) {
	n, err := in.source.Read(p)
	if errors.Is(err, io.EOF) && interrupted(in.ctx) {
		err = in.ctx.Err()
	}

	return n, err
}

// interruptDelay — сколько ждать сигнала о Ctrl+C после того, как ввод закончился.
// В консоли Windows он отстаёт меньше чем на миллисекунду, а если процессор
// полностью занят — на несколько миллисекунд.
const interruptDelay = 100 * time.Millisecond

// interrupted сообщает, прервана ли программа, и даёт сигналу время прийти.
func interrupted(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	case <-time.After(interruptDelay):
		return false
	}
}

// readPassword читает строку с терминала fd без показа на экране.
func readPassword(ctx context.Context, fd int) ([]byte, error) {
	state, err := term.GetState(fd)
	if err != nil {
		return nil, err
	}

	password, err := wait(ctx, func() ([]byte, error) { return term.ReadPassword(fd) })
	if ctx.Err() != nil {
		// Чтение осталось незаконченным, поэтому показ символов нужно включить
		// самим: иначе терминал остался бы «немым» и после выхода.
		return nil, errors.Join(ctx.Err(), term.Restore(fd, state))
	}

	return password, err
}

// wait выполняет read, но прекращает ждать, как только отменён ctx. Само чтение с
// терминала прервать нельзя, и без этого Ctrl+C не действовал бы.
//
// Прерванное чтение продолжается в фоне. Поэтому после отмены ctx новое не
// начинается: иначе один и тот же ввод читали бы две горутины сразу.
func wait[T any](ctx context.Context, read func() (T, error)) (T, error) {
	type result struct {
		value T
		err   error
	}

	if err := ctx.Err(); err != nil {
		var zero T

		return zero, err
	}

	done := make(chan result, 1)

	go func() {
		value, err := read()
		done <- result{value, err}
	}()

	select {
	case r := <-done:
		return r.value, r.err
	case <-ctx.Done():
		var zero T

		return zero, ctx.Err()
	}
}

// noAnswer объясняет, на какой вопрос не удалось получить ответ.
func noAnswer(question string, err error) error {
	if errors.Is(err, io.EOF) {
		return fmt.Errorf("ввод закончился, а значение «%s» не указано", question)
	}

	return err
}
