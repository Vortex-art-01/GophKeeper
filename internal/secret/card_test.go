package secret_test

import (
	"errors"
	"testing"

	"github.com/Vortex-art-01/GophKeeper/internal/secret"
)

func TestCardNormalizesFields(t *testing.T) {
	tests := []struct {
		field string
		value string
		want  string
	}{
		{field: "number", value: "4111 1111 1111 1111", want: "4111111111111111"},
		{field: "number", value: "4111-1111-1111-1111", want: "4111111111111111"},
		{field: "expiry", value: "12/28", want: "12/28"},
		{field: "expiry", value: "12/2028", want: "12/28"},
		{field: "expiry", value: "1228", want: "12/28"},
		{field: "expiry", value: " 01-30 ", want: "01/30"},
		{field: "holder", value: " ALICE ", want: "ALICE"},
		{field: "cvv", value: " 123 ", want: "123"},
	}

	for _, tt := range tests {
		card := &secret.Card{}
		if err := card.SetField(tt.field, tt.value); err != nil {
			t.Fatalf("SetField(%q, %q) returned error: %v", tt.field, tt.value, err)
		}

		for _, field := range card.Fields() {
			if field.Name == tt.field && field.Value != tt.want {
				t.Errorf("SetField(%q, %q) stored %q, want %q", tt.field, tt.value, field.Value, tt.want)
			}
		}
	}
}

func TestCardValidate(t *testing.T) {
	const visa = "4111111111111111"

	tests := []struct {
		name string
		card secret.Card
		want error
	}{
		{name: "только номер", card: secret.Card{Number: visa}},
		{name: "Мир", card: secret.Card{Number: "2200000000000004", Expiry: "01/30", CVV: "000"}},
		{name: "American Express с кодом из четырёх цифр", card: secret.Card{Number: "378282246310005", CVV: "1234"}},
		{name: "опечатка в номере", card: secret.Card{Number: "4111111111111112"}, want: secret.ErrInvalidCardNumber},
		{name: "переставлены соседние цифры", card: secret.Card{Number: "1411111111111111"}, want: secret.ErrInvalidCardNumber},
		{name: "буквы в номере", card: secret.Card{Number: "4111x11111111111"}, want: secret.ErrInvalidCardNumber},
		{name: "короткий номер", card: secret.Card{Number: "42"}, want: secret.ErrInvalidCardNumber},
		{name: "нет такого месяца", card: secret.Card{Number: visa, Expiry: "13/28"}, want: secret.ErrInvalidExpiry},
		{name: "срок словами", card: secret.Card{Number: visa, Expiry: "декабрь"}, want: secret.ErrInvalidExpiry},
		{name: "короткий CVV", card: secret.Card{Number: visa, CVV: "12"}, want: secret.ErrInvalidCVV},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := tt.card.Validate(); !errors.Is(err, tt.want) {
				t.Errorf("Validate() error = %v, want %v", err, tt.want)
			}
		})
	}
}
