package otp_test

import (
	"encoding/base32"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Vortex-art-01/GophKeeper/internal/otp"
)

func encode(secret string) string {
	return base32.StdEncoding.EncodeToString([]byte(secret))
}

// Контрольные значения из приложения B к RFC 6238.
func TestCodeRFC6238(t *testing.T) {
	secrets := map[otp.Algorithm]string{
		otp.SHA1:   encode("12345678901234567890"),
		otp.SHA256: encode("12345678901234567890123456789012"),
		otp.SHA512: encode("1234567890123456789012345678901234567890123456789012345678901234"),
	}

	tests := []struct {
		unix      int64
		algorithm otp.Algorithm
		want      string
	}{
		{59, otp.SHA1, "94287082"},
		{59, otp.SHA256, "46119246"},
		{59, otp.SHA512, "90693936"},
		{1111111109, otp.SHA1, "07081804"},
		{1111111109, otp.SHA256, "68084774"},
		{1111111109, otp.SHA512, "25091201"},
		{1234567890, otp.SHA1, "89005924"},
		{1234567890, otp.SHA256, "91819424"},
		{1234567890, otp.SHA512, "93441116"},
		{20000000000, otp.SHA1, "65353130"},
		{20000000000, otp.SHA256, "77737706"},
		{20000000000, otp.SHA512, "47863826"},
	}

	for _, tt := range tests {
		key := otp.Key{Secret: secrets[tt.algorithm], Algorithm: tt.algorithm, Digits: 8, Period: 30}

		code, err := key.Code(time.Unix(tt.unix, 0))
		if err != nil {
			t.Fatalf("Code(%d, %s) returned error: %v", tt.unix, tt.algorithm, err)
		}

		if code.Value != tt.want {
			t.Errorf("Code(%d, %s) = %s, want %s", tt.unix, tt.algorithm, code.Value, tt.want)
		}
	}
}

func TestCodeExpiresAt(t *testing.T) {
	key := otp.Key{Secret: encode("secret"), Algorithm: otp.SHA1, Digits: 6, Period: 30}

	for _, unix := range []int64{60, 75, 89} {
		code, err := key.Code(time.Unix(unix, 0))
		if err != nil {
			t.Fatalf("Code() returned error: %v", err)
		}

		if got := code.ExpiresAt.Unix(); got != 90 {
			t.Errorf("code issued at %d expires at %d, want 90", unix, got)
		}
	}
}

func TestParseURI(t *testing.T) {
	tests := []struct {
		name string
		uri  string
		want otp.Key
	}{
		{
			name: "все параметры",
			uri:  "otpauth://totp/ACME%20Co:john@example.com?secret=JBSWY3DPEHPK3PXP&issuer=ACME%20Co&algorithm=SHA256&digits=8&period=60",
			want: otp.Key{Secret: "JBSWY3DPEHPK3PXP", Issuer: "ACME Co", Account: "john@example.com", Algorithm: otp.SHA256, Digits: 8, Period: 60},
		},
		{
			name: "значения по умолчанию",
			uri:  "otpauth://totp/john?secret=JBSWY3DPEHPK3PXP",
			want: otp.Key{Secret: "JBSWY3DPEHPK3PXP", Account: "john", Algorithm: otp.SHA1, Digits: 6, Period: 30},
		},
		{
			name: "сервис только в метке, секрет в нижнем регистре",
			uri:  " otpauth://totp/GitHub:%20alice?secret=jbswy3dpehpk3pxp ",
			want: otp.Key{Secret: "JBSWY3DPEHPK3PXP", Issuer: "GitHub", Account: "alice", Algorithm: otp.SHA1, Digits: 6, Period: 30},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := otp.ParseURI(tt.uri)
			if err != nil {
				t.Fatalf("ParseURI() returned error: %v", err)
			}

			if got != tt.want {
				t.Errorf("ParseURI() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseURIRejects(t *testing.T) {
	tests := []struct {
		name string
		uri  string
		want error
	}{
		{name: "другая схема", uri: "https://example.com/?secret=JBSWY3DP", want: otp.ErrInvalidURI},
		{name: "не ссылка", uri: "otpauth://totp/%zz?secret=JBSWY3DP", want: otp.ErrInvalidURI},
		{name: "неизвестный тип", uri: "otpauth://motp/a?secret=JBSWY3DP", want: otp.ErrInvalidURI},
		{name: "коды по счётчику", uri: "otpauth://hotp/a?secret=JBSWY3DP&counter=1", want: otp.ErrHOTP},
		{name: "нет секрета", uri: "otpauth://totp/a", want: otp.ErrInvalidSecret},
		{name: "секрет не в base32", uri: "otpauth://totp/a?secret=01189998", want: otp.ErrInvalidSecret},
		{name: "неизвестный алгоритм", uri: "otpauth://totp/a?secret=JBSWY3DP&algorithm=MD5", want: otp.ErrInvalidAlgorithm},
		{name: "длина не число", uri: "otpauth://totp/a?secret=JBSWY3DP&digits=six", want: otp.ErrInvalidDigits},
		{name: "слишком длинный код", uri: "otpauth://totp/a?secret=JBSWY3DP&digits=9", want: otp.ErrInvalidDigits},
		{name: "период не число", uri: "otpauth://totp/a?secret=JBSWY3DP&period=1m", want: otp.ErrInvalidPeriod},
		{name: "нулевой период", uri: "otpauth://totp/a?secret=JBSWY3DP&period=0", want: otp.ErrInvalidPeriod},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := otp.ParseURI(tt.uri)
			if !errors.Is(err, tt.want) {
				t.Fatalf("ParseURI() error = %v, want %v", err, tt.want)
			}

			// Ссылка содержит секрет: в тексте ошибки, который увидит пользователь
			// или журнал, его быть не должно.
			if strings.Contains(err.Error(), "JBSWY3DP") {
				t.Errorf("error %q leaks the secret", err)
			}
		})
	}
}

func TestNormalizeSecret(t *testing.T) {
	for _, secret := range []string{"JBSWY3DP", "jbsw y3dp", "JBSW-Y3DP", "JBSWY3DP===="} {
		if got := otp.NormalizeSecret(secret); got != "JBSWY3DP" {
			t.Errorf("NormalizeSecret(%q) = %q, want JBSWY3DP", secret, got)
		}
	}
}

func TestCodeRejectsInvalidKey(t *testing.T) {
	if _, err := (otp.Key{}).Code(time.Now()); !errors.Is(err, otp.ErrInvalidSecret) {
		t.Errorf("Code() error = %v, want ErrInvalidSecret", err)
	}
}
