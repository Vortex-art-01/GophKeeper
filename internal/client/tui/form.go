package tui

import (
	"path/filepath"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/Vortex-art-01/GophKeeper/internal/client/fileio"
	"github.com/Vortex-art-01/GophKeeper/internal/client/vault"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
)

// maxEditable — самый длинный текст, который можно править на экране.
const maxEditable = 64 << 10

// Имена полей ввода, которые не связаны с полями записи.
const (
	inputName = "name"
	inputMeta = "meta"
	inputFile = "file"
)

// input — поле ввода: однострочное или многострочное.
type input struct {
	name    string
	label   string
	initial string
	hidden  bool // вводится вслепую

	line *textinput.Model
	area *textarea.Model

	// locked — почему значение нельзя изменить на экране; пусто, если можно.
	locked string
}

// newLine возвращает однострочное поле ввода.
func newLine(name, label, value string, hidden bool) *input {
	line := newTextInput()
	line.SetValue(value)
	line.CursorEnd()

	if hidden {
		line.EchoMode = textinput.EchoPassword
	}

	return &input{name: name, label: label, initial: value, hidden: hidden, line: &line, locked: lockReason(value, line.Value())}
}

// newArea возвращает многострочное поле ввода.
func newArea(name, label, value string) *input {
	in := &input{name: name, label: label, initial: value}

	area := textarea.New()
	area.ShowLineNumbers = false
	area.Prompt = "│ "
	area.MaxHeight = 0 // число строк не ограничено

	styles := area.Styles()
	styles.Cursor.Blink = false
	styles.Focused.CursorLine = lipgloss.NewStyle()
	styles.Blurred.CursorLine = lipgloss.NewStyle()
	area.SetStyles(styles)

	if len(value) > maxEditable {
		in.locked = "текст слишком длинный для этого экрана, замените его командой gophkeeper edit --file"
	} else {
		area.SetValue(value)
		in.locked = lockReason(value, area.Value())
	}

	in.area = &area

	return in
}

// newTextInput возвращает строку ввода в общем для всех экранов виде.
func newTextInput() textinput.Model {
	line := textinput.New()
	line.Prompt = ""
	line.EchoCharacter = '•'

	styles := line.Styles()
	styles.Cursor.Blink = false
	line.SetStyles(styles)

	return line
}

// lockReason запрещает правку значения, которое поле ввода не может сохранить
// точно: например, табуляцию оно заменяет пробелами.
func lockReason(original, shown string) string {
	if original == shown {
		return ""
	}

	return "есть символы, которые здесь не изменить, используйте команду gophkeeper edit"
}

// value возвращает введённое значение.
func (in *input) value() string {
	switch {
	case in.locked != "":
		return in.initial
	case in.area != nil:
		return in.area.Value()
	default:
		return in.line.Value()
	}
}

// focus передаёт полю ввод с клавиатуры.
func (in *input) focus() tea.Cmd {
	if in.area != nil {
		return in.area.Focus()
	}

	return in.line.Focus()
}

// blur забирает у поля ввод с клавиатуры.
func (in *input) blur() {
	if in.area != nil {
		in.area.Blur()
	} else {
		in.line.Blur()
	}
}

// update передаёт полю нажатие клавиши или вставленный текст.
func (in *input) update(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd

	switch {
	case in.locked != "":
	case in.area != nil:
		*in.area, cmd = in.area.Update(msg)
	default:
		*in.line, cmd = in.line.Update(msg)
	}

	return cmd
}

// reveal показывает или снова скрывает значение, которое вводится вслепую.
func (in *input) reveal(show bool) {
	switch {
	case !in.hidden:
	case show:
		in.line.EchoMode = textinput.EchoNormal
	default:
		in.line.EchoMode = textinput.EchoPassword
	}
}

// formScreen — форма из нескольких полей ввода.
type formScreen struct {
	title  string
	inputs []*input
	cursor int
	show   bool
	back   screen

	// submit сохраняет введённое. Поля, которые не изменились, в values не входят.
	// Если вернулась ошибка, форма остаётся открытой.
	submit func(m *model, values map[string]string) (screen, tea.Cmd, error)
}

// newForm возвращает форму, в которой выбрано первое поле.
func newForm(title string, back screen, inputs ...*input) *formScreen {
	inputs[0].focus()

	return &formScreen{title: title, inputs: inputs, back: back}
}

// addForm возвращает форму новой записи типа kind.
func addForm(kind secret.Kind, back screen) screen {
	payload, err := secret.New(kind)
	if err != nil {
		panic(err) // типы берутся из secret.Kinds, неизвестных среди них нет
	}

	form := newForm("Новая запись: "+kind.Title(), back, recordInputs(secret.Secret{Payload: payload})...)

	form.submit = func(m *model, values map[string]string) (screen, tea.Cmd, error) {
		content, err := apply(secret.Secret{Payload: payload}, values)
		if err != nil {
			return nil, nil, err
		}

		rec, err := m.vault.Add(content)
		if err != nil {
			return nil, nil, err
		}

		cmd := m.changed("Запись «" + rec.Secret.Name + "» добавлена")
		m.list.moveTo(rec.ID)

		return m.list, cmd, nil
	}

	return form
}

// editForm возвращает форму изменения записи.
func editForm(rec vault.Record, back screen) screen {
	form := newForm("Изменить: "+rec.Secret.Name, back, recordInputs(rec.Secret)...)

	form.submit = func(m *model, values map[string]string) (screen, tea.Cmd, error) {
		if len(values) == 0 {
			return m.resume(back), nil, nil
		}

		changed := rec

		var err error
		if changed.Secret, err = apply(rec.Secret, values); err != nil {
			return nil, nil, err
		}

		updated, err := m.vault.Update(changed)
		if err != nil {
			return nil, nil, err
		}

		message := "Запись «" + updated.Secret.Name + "» изменена"
		if updated.ID != rec.ID {
			message = "Запись тем временем изменилась на другом устройстве, ваша версия сохранена отдельно: «" + updated.Secret.Name + "»"
		}

		cmd := m.changed(message)
		m.list.moveTo(updated.ID)

		return &detailScreen{rec: updated, height: 1}, cmd, nil
	}

	return form
}

// saveFileForm возвращает форму, которая спрашивает, куда сохранить содержимое
// записи.
func saveFileForm(rec vault.Record, back screen) screen {
	name := rec.Secret.Name + ".txt"
	if file, ok := rec.Secret.Payload.(*secret.Binary); ok && file.FileName != "" {
		name = file.FileName
	}

	form := newForm("Сохранить в файл: "+rec.Secret.Name, back, newLine(inputFile, "Файл", name, false))

	form.submit = func(m *model, _ map[string]string) (screen, tea.Cmd, error) {
		path := form.inputs[0].value()
		if err := fileio.Create(path, fileContent(rec.Secret.Payload)); err != nil {
			return nil, nil, err
		}

		m.say("Сохранено в " + path)

		return m.resume(back), nil, nil
	}

	return form
}

// recordInputs возвращает поля ввода для записи. Они строятся по описанию типа
// данных, поэтому для нового типа менять здесь ничего не нужно.
func recordInputs(content secret.Secret) []*input {
	inputs := []*input{newLine(inputName, "Название", content.Name, false)}

	if file, ok := content.Payload.(*secret.Binary); ok {
		label := "Путь к файлу"
		if len(file.Content) > 0 {
			label = "Путь к новому файлу"
		}

		inputs = append(inputs, newLine(inputFile, label, "", false))
	}

	for _, field := range content.Payload.Fields() {
		label := field.Label
		if field.Format != "" {
			label += " (" + field.Format + ")"
		}

		switch {
		case field.ReadOnly:
		case field.Multiline:
			inputs = append(inputs, newArea(field.Name, label, field.Value))
		default:
			inputs = append(inputs, newLine(field.Name, label, field.Value, field.Sensitive))
		}
	}

	return append(inputs, newArea(inputMeta, "Метаинформация", content.Metadata))
}

// apply возвращает копию записи со значениями, которые изменил пользователь. Сама
// запись остаётся прежней: если сохранить копию не удастся, пользователь исправит
// значения и попробует ещё раз.
func apply(content secret.Secret, values map[string]string) (secret.Secret, error) {
	content.Payload = content.Payload.Clone()

	if name, ok := values[inputName]; ok {
		content.Name = name
	}

	if metadata, ok := values[inputMeta]; ok {
		content.Metadata = metadata
	}

	if path, ok := values[inputFile]; ok {
		raw, err := fileio.Read(path)
		if err != nil {
			return content, err
		}

		content.Payload = &secret.Binary{FileName: filepath.Base(path), Content: raw}
	}

	// Порядок важен: ссылка otpauth:// в первом поле заполняет и остальные, а
	// введённое в них пользователем важнее.
	for _, field := range content.Payload.Fields() {
		if value, ok := values[field.Name]; ok {
			if err := content.Payload.SetField(field.Name, value); err != nil {
				return content, err
			}
		}
	}

	return content, nil
}

// update обрабатывает нажатие клавиши или вставку текста.
func (s *formScreen) update(m *model, msg tea.Msg) (screen, tea.Cmd) {
	current := s.inputs[s.cursor]

	press, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return s, current.update(msg)
	}

	// В многострочном поле Enter и стрелки нужны самому полю.
	multiline := current.area != nil && current.locked == "" && key.Matches(press, keyUp, keyDown, keyChoose)

	switch {
	case key.Matches(press, keyCancel):
		return m.resume(s.back), nil
	case key.Matches(press, keySubmit):
		return s.save(m)
	case key.Matches(press, keyReveal):
		s.show = !s.show
		for _, in := range s.inputs {
			in.reveal(s.show)
		}

		return s, nil
	case multiline:
		return s, current.update(msg)
	case key.Matches(press, keyPrev):
		return s, s.moveTo(s.cursor - 1)
	case key.Matches(press, keyNext):
		return s, s.moveTo(s.cursor + 1)
	case key.Matches(press, keyChoose) && s.cursor == len(s.inputs)-1:
		return s.save(m)
	case key.Matches(press, keyChoose):
		return s, s.moveTo(s.cursor + 1)
	default:
		return s, current.update(msg)
	}
}

// moveTo выбирает поле с номером index; после последнего идёт первое.
func (s *formScreen) moveTo(index int) tea.Cmd {
	s.inputs[s.cursor].blur()
	s.cursor = (index + len(s.inputs)) % len(s.inputs)

	return s.inputs[s.cursor].focus()
}

// save собирает изменённые значения и сохраняет их.
func (s *formScreen) save(m *model) (screen, tea.Cmd) {
	values := make(map[string]string)

	for _, in := range s.inputs {
		if value := in.value(); value != in.initial {
			values[in.name] = value
		}
	}

	next, cmd, err := s.submit(m, values)
	if err != nil {
		m.fail(err)

		return s, nil
	}

	return next, cmd
}

// view показывает поля ввода. Многострочные делят между собой свободное место.
func (s *formScreen) view(_ *model, width, height int) string {
	areas := 0
	labelWidth := 0

	for _, in := range s.inputs {
		if in.area != nil {
			areas++
		} else {
			labelWidth = max(labelWidth, lipgloss.Width(in.label))
		}
	}

	labelWidth = min(labelWidth, width/2)

	areaHeight := 0
	if areas > 0 {
		// Заголовок с пустой строкой, однострочные поля и подписи многострочных.
		areaHeight = max((height-2-len(s.inputs))/areas, 2)
	}

	var lines []string

	focused := 0 // строка, которая обязательно должна быть видна

	for i, in := range s.inputs {
		label := styleLabel
		if i == s.cursor {
			label = styleCursor
			focused = len(lines)
		}

		switch {
		case in.locked != "":
			lines = append(lines, label.Render(in.label)+"  "+styleFaint.Render(fit(in.locked, width-lipgloss.Width(in.label)-2)))
		case in.area != nil:
			in.area.SetWidth(width)
			in.area.SetHeight(areaHeight)
			lines = append(lines, label.Render(in.label))
			lines = append(lines, strings.Split(in.area.View(), "\n")...)
		default:
			in.line.SetWidth(max(width-labelWidth-3, 1))
			lines = append(lines, label.Render(pad(fit(in.label, labelWidth), labelWidth))+"  "+in.line.View())
		}
	}

	visible := max(height-2, 1)
	first := max(min(focused, len(lines)-visible), 0)

	return strings.Join(append([]string{styleTitle.Render(fit(s.title, width)), ""}, lines[first:]...), "\n")
}

// keys перечисляет клавиши экрана.
func (s *formScreen) keys() []key.Binding {
	keys := []key.Binding{keySubmit, keyCancel}

	if slices.ContainsFunc(s.inputs, func(in *input) bool { return in.hidden }) {
		keys = append(keys, keyReveal)
	}

	return append(keys, keyNext, keyPrev)
}
