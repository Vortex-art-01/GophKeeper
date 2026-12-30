package secret_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Vortex-art-01/GophKeeper/internal/otp"
	"github.com/Vortex-art-01/GophKeeper/internal/secret"
)

// samples возвращает по одной правильной записи каждого типа.
func samples() []secret.Secret {
	return []secret.Secret{
		{
			Name:     "github",
			Metadata: "сайт: github.com\nкоды восстановления: 1111 2222",
			Payload:  &secret.Credentials{Login: "alice", Password: "p@ss <&> слово"},
		},
		{Name: "заметка", Payload: &secret.Text{Content: "первая строка\nвторая строка"}},
		{Name: "ключ", Payload: &secret.Binary{FileName: "id_ed25519", Content: []byte{0, 1, 2, 0xff, 0xfe, '\n'}}},
		{Name: "карта", Payload: &secret.Card{Number: "4111111111111111", Holder: "ALICE SMITH", Expiry: "12/28", CVV: "123"}},
		{Name: "2fa", Payload: &secret.OTP{
			Secret: "JBSWY3DPEHPK3PXP", Issuer: "GitHub", Account: "alice", Algorithm: "SHA1", Digits: 6, Period: 30,
		}},
	}
}

func TestSamplesCoverAllKinds(t *testing.T) {
	covered := make(map[secret.Kind]bool)
	for _, s := range samples() {
		covered[s.Payload.Kind()] = true
	}

	for _, kind := range secret.Kinds() {
		if !covered[kind] {
			t.Errorf("no sample for kind %q", kind)
		}
	}
}

func TestMarshalRoundTrip(t *testing.T) {
	for _, want := range samples() {
		t.Run(string(want.Payload.Kind()), func(t *testing.T) {
			if err := want.Validate(); err != nil {
				t.Fatalf("Validate() returned error: %v", err)
			}

			raw, err := want.MarshalBinary()
			if err != nil {
				t.Fatalf("MarshalBinary() returned error: %v", err)
			}

			var got secret.Secret
			if err := got.UnmarshalBinary(raw); err != nil {
				t.Fatalf("UnmarshalBinary() returned error: %v", err)
			}

			if !got.Equal(want) {
				t.Errorf("round trip changed the secret: got %+v, want %+v", got, want)
			}

			if got.Name != want.Name || got.Metadata != want.Metadata || got.Payload.Kind() != want.Payload.Kind() {
				t.Errorf("got %q/%q/%s, want %q/%q/%s", got.Name, got.Metadata, got.Payload.Kind(),
					want.Name, want.Metadata, want.Payload.Kind())
			}
		})
	}
}

// Содержимое файла хранится как есть, иначе base64 увеличил бы запись на треть.
func TestMarshalKeepsFileRaw(t *testing.T) {
	content := bytes.Repeat([]byte{0xff}, 100_000)

	raw, err := secret.Secret{Name: "file", Payload: &secret.Binary{Content: content}}.MarshalBinary()
	if err != nil {
		t.Fatalf("MarshalBinary() returned error: %v", err)
	}

	if overhead := len(raw) - len(content); overhead > 200 {
		t.Errorf("encoding adds %d bytes to the file, want at most 200", overhead)
	}

	var got secret.Secret
	if err := got.UnmarshalBinary(raw); err != nil {
		t.Fatalf("UnmarshalBinary() returned error: %v", err)
	}

	// Запись не должна ссылаться на чужой буфер: его могут использовать повторно.
	clear(raw)

	if file := got.Payload.(*secret.Binary); !bytes.Equal(file.Content, content) {
		t.Error("the decoded file changed together with the source buffer")
	}
}

func TestEqual(t *testing.T) {
	a := secret.Secret{Name: "a", Payload: &secret.Credentials{Login: "alice", Password: "1"}}
	b := secret.Secret{Name: "a", Payload: &secret.Credentials{Login: "alice", Password: "2"}}

	if !a.Equal(a) {
		t.Error("a secret must be equal to itself")
	}

	if a.Equal(b) {
		t.Error("secrets with different passwords must not be equal")
	}

	if (secret.Secret{}).Equal(secret.Secret{}) {
		t.Error("secrets without payload cannot be compared and must not be equal")
	}
}

func TestClone(t *testing.T) {
	for _, original := range samples() {
		clone := original
		clone.Payload = original.Payload.Clone()

		if !clone.Equal(original) {
			t.Errorf("clone of %s differs from the original", original.Payload.Kind())
		}

		for _, field := range clone.Payload.Fields() {
			if field.ReadOnly || field.Name == "digits" || field.Name == "period" {
				continue
			}

			if err := clone.Payload.SetField(field.Name, "другое"); err != nil {
				t.Fatalf("SetField(%s) returned error: %v", field.Name, err)
			}
		}

		if clone.Equal(original) {
			t.Errorf("change of the %s clone affected the original", original.Payload.Kind())
		}
	}
}

func TestMarshalWithoutPayload(t *testing.T) {
	if _, err := (secret.Secret{Name: "empty"}).MarshalBinary(); !errors.Is(err, secret.ErrUnknownKind) {
		t.Errorf("MarshalBinary() error = %v, want ErrUnknownKind", err)
	}
}

func TestUnmarshalRejects(t *testing.T) {
	frame := func(head string) []byte {
		return append([]byte{0, 0, 0, byte(len(head))}, head...)
	}

	tests := []struct {
		name string
		raw  []byte
		want error
	}{
		{name: "пусто", want: secret.ErrMalformed},
		{name: "обрывается на длине", raw: []byte{0, 0, 1}, want: secret.ErrMalformed},
		{name: "длина больше данных", raw: []byte{0xff, 0xff, 0xff, 0xff, '{'}, want: secret.ErrMalformed},
		{name: "заголовок не JSON", raw: frame("{"), want: secret.ErrMalformed},
		{name: "поля не того вида", raw: frame(`{"kind":"password","name":"a","data":[1]}`), want: secret.ErrMalformed},
		{name: "нет полей", raw: frame(`{"kind":"password","name":"a"}`), want: secret.ErrMalformed},
		{name: "тип из будущей версии", raw: frame(`{"kind":"passkey","name":"a","data":{}}`), want: secret.ErrUnknownKind},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var s secret.Secret
			if err := s.UnmarshalBinary(tt.raw); !errors.Is(err, tt.want) {
				t.Errorf("UnmarshalBinary() error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestValidateRejects(t *testing.T) {
	password := &secret.Credentials{Password: "secret"}

	tests := []struct {
		name   string
		secret secret.Secret
		want   error
	}{
		{name: "нет названия", secret: secret.Secret{Name: "  ", Payload: password}, want: secret.ErrEmptyName},
		{name: "длинное название", secret: secret.Secret{Name: strings.Repeat("я", secret.MaxNameLength+1), Payload: password}, want: secret.ErrInvalidName},
		{name: "название в две строки", secret: secret.Secret{Name: "a\nb", Payload: password}, want: secret.ErrInvalidName},
		{name: "метаинформация не UTF-8", secret: secret.Secret{Name: "a", Metadata: "\xff", Payload: password}, want: secret.ErrInvalidMetadata},
		{name: "огромная метаинформация", secret: secret.Secret{Name: "a", Metadata: strings.Repeat("a", 64<<10+1), Payload: password}, want: secret.ErrInvalidMetadata},
		{name: "нет содержимого", secret: secret.Secret{Name: "a"}, want: secret.ErrUnknownKind},
		{name: "пароль не UTF-8", secret: secret.Secret{Name: "a", Payload: &secret.Credentials{Password: "\xff"}}, want: secret.ErrInvalidField},
		{name: "логин в две строки", secret: secret.Secret{Name: "a", Payload: &secret.Credentials{Login: "a\nb", Password: "p"}}, want: secret.ErrInvalidField},
		{name: "пустой пароль", secret: secret.Secret{Name: "a", Payload: &secret.Credentials{Login: "alice"}}, want: secret.ErrEmptyPassword},
		{name: "пустой текст", secret: secret.Secret{Name: "a", Payload: &secret.Text{}}, want: secret.ErrEmptyText},
		{name: "огромный текст", secret: secret.Secret{Name: "a", Payload: &secret.Text{Content: strings.Repeat("a", secret.MaxContentSize+1)}}, want: secret.ErrTooLarge},
		{name: "пустой файл", secret: secret.Secret{Name: "a", Payload: &secret.Binary{FileName: "a"}}, want: secret.ErrEmptyFile},
		{name: "огромный файл", secret: secret.Secret{Name: "a", Payload: &secret.Binary{Content: make([]byte, secret.MaxContentSize+1)}}, want: secret.ErrTooLarge},
		{name: "нет номера карты", secret: secret.Secret{Name: "a", Payload: &secret.Card{}}, want: secret.ErrInvalidCardNumber},
		{name: "нет секрета OTP", secret: secret.Secret{Name: "a", Payload: &secret.OTP{Algorithm: "SHA1", Digits: 6, Period: 30}}, want: otp.ErrInvalidSecret},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.secret.Validate(); !errors.Is(err, tt.want) {
				t.Errorf("Validate() error = %v, want %v", err, tt.want)
			}
		})
	}
}

// Подсказка видна в списке записей, поэтому секретных значений в ней быть не
// должно.
func TestHintHidesSensitiveFields(t *testing.T) {
	for _, s := range samples() {
		hint := s.Payload.Hint()

		for _, field := range s.Payload.Fields() {
			if field.Sensitive && field.Value != "" && strings.Contains(hint, field.Value) {
				t.Errorf("hint %q of %s reveals the field %q", hint, s.Payload.Kind(), field.Name)
			}
		}
	}
}

func TestHint(t *testing.T) {
	tests := []struct {
		name    string
		payload secret.Payload
		want    string
	}{
		{name: "логин", payload: &secret.Credentials{Login: "alice", Password: "1"}, want: "alice"},
		{name: "текст", payload: &secret.Text{Content: "привет"}, want: "12 Б"},
		{name: "файл", payload: &secret.Binary{FileName: "a.pem", Content: make([]byte, 1536)}, want: "a.pem, 1,5 КиБ"},
		{name: "большой файл без имени", payload: &secret.Binary{Content: make([]byte, 5<<20)}, want: "5,0 МиБ"},
		{name: "карта", payload: &secret.Card{Number: "4111111111111234", Expiry: "01/30"}, want: "•••• 1234, до 01/30"},
		{name: "карта без срока", payload: &secret.Card{Number: "4111111111111234"}, want: "•••• 1234"},
		{name: "коды", payload: &secret.OTP{Issuer: "GitHub", Account: "alice"}, want: "GitHub, alice"},
		{name: "коды без сервиса", payload: &secret.OTP{Account: "alice"}, want: "alice"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.payload.Hint(); got != tt.want {
				t.Errorf("Hint() = %q, want %q", got, tt.want)
			}
		})
	}
}

// Каждое поле, которое содержимое называет изменяемым, должно приниматься
// обратно под тем же именем.
func TestSetFieldRoundTrip(t *testing.T) {
	for _, s := range samples() {
		kind := s.Payload.Kind()

		restored, err := secret.New(kind)
		if err != nil {
			t.Fatalf("New(%s) returned error: %v", kind, err)
		}

		for _, field := range s.Payload.Fields() {
			if field.ReadOnly {
				if err := restored.SetField(field.Name, field.Value); !errors.Is(err, secret.ErrUnknownField) {
					t.Errorf("%s: setting read-only field %q returned %v, want ErrUnknownField", kind, field.Name, err)
				}

				continue
			}

			if err := restored.SetField(field.Name, field.Value); err != nil {
				t.Errorf("%s: SetField(%q) returned error: %v", kind, field.Name, err)
			}
		}

		if file, ok := s.Payload.(*secret.Binary); ok {
			restored.(*secret.Binary).Content = file.Content
		}

		if !s.Equal(secret.Secret{Name: s.Name, Metadata: s.Metadata, Payload: restored}) {
			t.Errorf("%s: fields do not restore the payload: got %+v, want %+v", kind, restored, s.Payload)
		}

		if err := restored.SetField("no-such-field", "x"); !errors.Is(err, secret.ErrUnknownField) {
			t.Errorf("%s: unknown field returned %v, want ErrUnknownField", kind, err)
		}
	}
}

func TestParseKind(t *testing.T) {
	for _, kind := range secret.Kinds() {
		if got, err := secret.ParseKind(" " + strings.ToUpper(string(kind)) + " "); err != nil || got != kind {
			t.Errorf("ParseKind(%q) = %q, %v, want the same kind", kind, got, err)
		}

		if kind.Title() == string(kind) {
			t.Errorf("kind %q has no title", kind)
		}
	}

	if _, err := secret.ParseKind("passkey"); !errors.Is(err, secret.ErrUnknownKind) {
		t.Errorf("ParseKind() error = %v, want ErrUnknownKind", err)
	}

	if got := secret.Kind("passkey").Title(); got != "passkey" {
		t.Errorf("Title() of an unknown kind = %q, want its name", got)
	}
}

func TestOTPFromURI(t *testing.T) {
	payload, err := secret.New(secret.KindOTP)
	if err != nil {
		t.Fatalf("New() returned error: %v", err)
	}

	uri := "otpauth://totp/GitHub:alice?secret=GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ&digits=8"
	if err := payload.SetField("secret", uri); err != nil {
		t.Fatalf("SetField() returned error: %v", err)
	}

	key := payload.(*secret.OTP)
	if key.Issuer != "GitHub" || key.Account != "alice" || key.Digits != 8 {
		t.Errorf("the link was not parsed: %+v", key)
	}

	code, err := key.Code(time.Unix(59, 0))
	if err != nil {
		t.Fatalf("Code() returned error: %v", err)
	}

	if code.Value != "94287082" {
		t.Errorf("Code() = %s, want 94287082", code.Value)
	}

	if err := payload.SetField("secret", "otpauth://hotp/a?secret=JBSWY3DP"); !errors.Is(err, otp.ErrHOTP) {
		t.Errorf("SetField() error = %v, want ErrHOTP", err)
	}
}

func TestOTPRejectsNonNumericSettings(t *testing.T) {
	key := &secret.OTP{}

	if err := key.SetField("digits", "six"); !errors.Is(err, otp.ErrInvalidDigits) {
		t.Errorf("SetField(digits) error = %v, want ErrInvalidDigits", err)
	}

	if err := key.SetField("period", ""); !errors.Is(err, otp.ErrInvalidPeriod) {
		t.Errorf("SetField(period) error = %v, want ErrInvalidPeriod", err)
	}
}
