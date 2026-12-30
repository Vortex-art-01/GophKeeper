package protocol_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/Vortex-art-01/GophKeeper/internal/protocol"
)

func TestNormalizeLogin(t *testing.T) {
	tests := []struct {
		name  string
		login string
		want  string
	}{
		{name: "обычный", login: "alice", want: "alice"},
		{name: "регистр и пробелы по краям", login: "  Alice@Example.COM ", want: "alice@example.com"},
		{name: "кириллица", login: "Вася", want: "вася"},
		// На macOS «й» может прийти двумя символами: «и» и знаком краткости.
		{name: "составные символы", login: "андреи\u0306", want: "андрей"},
		{name: "наибольшая длина", login: strings.Repeat("я", 64), want: strings.Repeat("я", 64)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := protocol.NormalizeLogin(tt.login)
			if err != nil {
				t.Fatalf("NormalizeLogin(%q) returned error: %v", tt.login, err)
			}

			if got != tt.want {
				t.Errorf("NormalizeLogin(%q) = %q, want %q", tt.login, got, tt.want)
			}
		})
	}
}

func TestNormalizeLoginRejects(t *testing.T) {
	tests := []struct {
		name  string
		login string
	}{
		{name: "пустой"},
		{name: "одни пробелы", login: " \t "},
		{name: "пробел внутри", login: "alice smith"},
		{name: "управляющий символ", login: "alice\x00"},
		{name: "слишком длинный", login: strings.Repeat("a", 65)},
		{name: "не UTF-8", login: "alice\xff"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := protocol.NormalizeLogin(tt.login); !errors.Is(err, protocol.ErrInvalidLogin) {
				t.Errorf("NormalizeLogin(%q) = %q, %v, want ErrInvalidLogin", tt.login, got, err)
			}
		})
	}
}

func TestBearer(t *testing.T) {
	if token, ok := protocol.ParseBearer(protocol.FormatBearer("secret")); !ok || token != "secret" {
		t.Errorf("ParseBearer(FormatBearer) = %q, %v, want the same token", token, ok)
	}

	if token, ok := protocol.ParseBearer("bearer secret"); !ok || token != "secret" {
		t.Errorf("ParseBearer must ignore the scheme case, got %q, %v", token, ok)
	}

	for _, value := range []string{"", "Bearer", "Bearer ", "Basic c2VjcmV0", "secret"} {
		if token, ok := protocol.ParseBearer(value); ok {
			t.Errorf("ParseBearer(%q) = %q, want failure", value, token)
		}
	}
}
