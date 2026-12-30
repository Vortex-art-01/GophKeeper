package secret

import "errors"

// ErrEmptyPassword возвращается, если у пары логин и пароль нет пароля.
var ErrEmptyPassword = errors.New("пароль не может быть пустым")

// Credentials — пара логин и пароль.
type Credentials struct {
	// Login — имя пользователя. Может быть пустым: у пароля от Wi-Fi логина нет.
	Login string `json:"login,omitempty"`
	// Password — пароль.
	Password string `json:"password"`
}

// Kind возвращает [KindPassword].
func (*Credentials) Kind() Kind { return KindPassword }

// Hint возвращает логин.
func (c *Credentials) Hint() string { return c.Login }

// Fields возвращает логин и пароль.
func (c *Credentials) Fields() []Field {
	return []Field{
		{Name: "login", Label: "Логин", Value: c.Login, Optional: true},
		{Name: "password", Label: "Пароль", Value: c.Password, Sensitive: true},
	}
}

// SetField задаёт логин или пароль.
func (c *Credentials) SetField(name, value string) error {
	switch name {
	case "login":
		c.Login = value
	case "password":
		c.Password = value
	default:
		return unknownField(c.Kind(), name)
	}

	return nil
}

// Validate проверяет, что пароль задан.
func (c *Credentials) Validate() error {
	if c.Password == "" {
		return ErrEmptyPassword
	}

	return nil
}

// Clone возвращает копию.
func (c *Credentials) Clone() Payload {
	clone := *c

	return &clone
}
