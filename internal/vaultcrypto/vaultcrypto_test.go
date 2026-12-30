package vaultcrypto

import (
	"bytes"
	"encoding/hex"
	"errors"
	"testing"
)

// testParams — самые лёгкие параметры из допустимых, чтобы тесты шли быстро.
func testParams(salt string) KDFParams {
	return KDFParams{Salt: []byte(salt), Time: minTime, Memory: minMemory, Threads: 1}
}

func derive(t *testing.T, password string, params KDFParams) *MasterKey {
	t.Helper()

	key, err := DeriveMasterKey([]byte(password), params)
	if err != nil {
		t.Fatalf("DeriveMasterKey() returned error: %v", err)
	}

	return key
}

func TestDeriveMasterKey(t *testing.T) {
	params := testParams("0123456789abcdef")
	key := derive(t, "correct horse", params)

	if key.auth == key.wrap {
		t.Error("the authentication and wrapping keys must differ")
	}

	if again := derive(t, "correct horse", params); *again != *key {
		t.Error("the same password must give the same keys")
	}

	if other := derive(t, "correct horsf", params); other.auth == key.auth || other.wrap == key.wrap {
		t.Error("another password must give other keys")
	}

	if other := derive(t, "correct horse", testParams("fedcba9876543210")); other.auth == key.auth || other.wrap == key.wrap {
		t.Error("another salt must give other keys")
	}
}

// Ключи зависят только от пароля и параметров. Если это значение изменится,
// пользователи прежних версий не смогут ни войти, ни прочитать свои данные.
func TestDeriveMasterKeyIsStable(t *testing.T) {
	key := derive(t, "correct horse", testParams("0123456789abcdef"))

	if got := hex.EncodeToString(key.AuthKey()); got != goldenAuthKey {
		t.Errorf("AuthKey() = %s, want %s", got, goldenAuthKey)
	}
}

// Запись, зашифрованная первой версией программы, должна читаться всегда.
func TestOpenGoldenRecord(t *testing.T) {
	sealed, err := hex.DecodeString(goldenRecord)
	if err != nil {
		t.Fatalf("failed to decode the golden record: %v", err)
	}

	key := &VaultKey{}
	copy(key.key[:], "0123456789abcdef0123456789abcdef")

	plaintext, err := key.Open("record-1", sealed)
	if err != nil {
		t.Fatalf("Open() returned error: %v", err)
	}

	if string(plaintext) != "golden" {
		t.Errorf("Open() = %q, want %q", plaintext, "golden")
	}
}

// «й» одним символом и «и» со знаком краткости выглядят одинаково, и пароль с
// ними должен быть одним и тем же.
func TestDeriveMasterKeyNormalizesPassword(t *testing.T) {
	params := testParams("0123456789abcdef")

	if *derive(t, "мой пароль", params) != *derive(t, "мои\u0306 пароль", params) {
		t.Error("equivalent Unicode passwords must give the same keys")
	}
}

func TestDeriveMasterKeyKeepsPassword(t *testing.T) {
	password := []byte("correct horse")

	if _, err := DeriveMasterKey(password, testParams("0123456789abcdef")); err != nil {
		t.Fatalf("DeriveMasterKey() returned error: %v", err)
	}

	if string(password) != "correct horse" {
		t.Errorf("the caller's password was changed to %q", password)
	}
}

func TestNewKDFParams(t *testing.T) {
	a, b := NewKDFParams(), NewKDFParams()

	if err := a.Validate(); err != nil {
		t.Errorf("default parameters are rejected: %v", err)
	}

	if bytes.Equal(a.Salt, b.Salt) {
		t.Error("every user must get their own salt")
	}
}

func TestKDFParamsValidate(t *testing.T) {
	tests := []struct {
		name   string
		change func(*KDFParams)
	}{
		{name: "короткая соль", change: func(p *KDFParams) { p.Salt = p.Salt[:8] }},
		{name: "длинная соль", change: func(p *KDFParams) { p.Salt = make([]byte, maxSaltSize+1) }},
		{name: "мало проходов", change: func(p *KDFParams) { p.Time = 1 }},
		{name: "много проходов", change: func(p *KDFParams) { p.Time = maxTime + 1 }},
		{name: "мало памяти", change: func(p *KDFParams) { p.Memory = 8 }},
		{name: "вся память", change: func(p *KDFParams) { p.Memory = 1 << 31 }},
		{name: "нет потоков", change: func(p *KDFParams) { p.Threads = 0 }},
		{name: "много потоков", change: func(p *KDFParams) { p.Threads = 255 }},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			params := testParams("0123456789abcdef")
			tt.change(&params)

			// Проверяется и сам вывод ключей: клиент не должен начать его с
			// параметрами, которые подсунул сервер.
			if _, err := DeriveMasterKey([]byte("password"), params); !errors.Is(err, ErrInvalidKDFParams) {
				t.Errorf("DeriveMasterKey() error = %v, want ErrInvalidKDFParams", err)
			}
		})
	}
}

func TestWrapVaultKey(t *testing.T) {
	master := derive(t, "correct horse", testParams("0123456789abcdef"))
	vault := NewVaultKey()

	wrapped, err := master.WrapVaultKey(vault)
	if err != nil {
		t.Fatalf("WrapVaultKey() returned error: %v", err)
	}

	if bytes.Contains(wrapped, vault.key[:]) {
		t.Fatal("the wrapped key contains the vault key in plain form")
	}

	got, err := master.UnwrapVaultKey(wrapped)
	if err != nil {
		t.Fatalf("UnwrapVaultKey() returned error: %v", err)
	}

	if *got != *vault {
		t.Error("the unwrapped key differs from the original")
	}

	other := derive(t, "wrong password", testParams("0123456789abcdef"))
	if _, err := other.UnwrapVaultKey(wrapped); !errors.Is(err, ErrDecrypt) {
		t.Errorf("UnwrapVaultKey() with a wrong password: error = %v, want ErrDecrypt", err)
	}
}

func TestUnwrapVaultKeyRejectsWrongSize(t *testing.T) {
	master := &MasterKey{}

	wrapped, err := seal(master.wrap[:], []byte("short"), aadVaultKey)
	if err != nil {
		t.Fatalf("seal() returned error: %v", err)
	}

	if _, err := master.UnwrapVaultKey(wrapped); !errors.Is(err, ErrDecrypt) {
		t.Errorf("UnwrapVaultKey() error = %v, want ErrDecrypt", err)
	}
}

func TestSealOpen(t *testing.T) {
	key := NewVaultKey()

	for _, plaintext := range [][]byte{nil, []byte("secret"), bytes.Repeat([]byte("x"), 100_000)} {
		sealed, err := key.Seal("record-1", plaintext)
		if err != nil {
			t.Fatalf("Seal() returned error: %v", err)
		}

		if len(sealed) != len(plaintext)+Overhead {
			t.Errorf("sealed %d bytes into %d, want overhead of %d", len(plaintext), len(sealed), Overhead)
		}

		got, err := key.Open("record-1", sealed)
		if err != nil {
			t.Fatalf("Open() returned error: %v", err)
		}

		if !bytes.Equal(got, plaintext) {
			t.Error("Open() returned other data than was sealed")
		}
	}
}

// Одинаковые данные шифруются по-разному, иначе сервер видел бы, какие записи
// совпадают.
func TestSealIsRandomized(t *testing.T) {
	key := NewVaultKey()

	a, errA := key.Seal("record-1", []byte("secret"))
	b, errB := key.Seal("record-1", []byte("secret"))

	if errA != nil || errB != nil {
		t.Fatalf("Seal() returned errors: %v, %v", errA, errB)
	}

	if bytes.Equal(a, b) {
		t.Error("two ciphertexts of the same data are equal")
	}
}

func TestOpenRejects(t *testing.T) {
	key := NewVaultKey()

	sealed, err := key.Seal("record-1", []byte("secret"))
	if err != nil {
		t.Fatalf("Seal() returned error: %v", err)
	}

	t.Run("чужая запись", func(t *testing.T) {
		if _, err := key.Open("record-2", sealed); !errors.Is(err, ErrDecrypt) {
			t.Errorf("Open() error = %v, want ErrDecrypt", err)
		}
	})

	t.Run("чужой ключ", func(t *testing.T) {
		if _, err := NewVaultKey().Open("record-1", sealed); !errors.Is(err, ErrDecrypt) {
			t.Errorf("Open() error = %v, want ErrDecrypt", err)
		}
	})

	t.Run("изменён любой байт", func(t *testing.T) {
		for i := range sealed {
			changed := bytes.Clone(sealed)
			changed[i] ^= 1

			want := ErrDecrypt
			if i == 0 {
				want = ErrUnsupportedFormat
			}

			if _, err := key.Open("record-1", changed); !errors.Is(err, want) {
				t.Errorf("byte %d: Open() error = %v, want %v", i, err, want)
			}
		}
	})

	t.Run("обрезан", func(t *testing.T) {
		for n := range sealed {
			if _, err := key.Open("record-1", sealed[:n]); err == nil {
				t.Errorf("Open() accepted a ciphertext truncated to %d bytes", n)
			}
		}
	})
}

func TestWipe(t *testing.T) {
	master := derive(t, "correct horse", testParams("0123456789abcdef"))
	master.Wipe()

	if *master != (MasterKey{}) {
		t.Error("MasterKey.Wipe() left the keys in memory")
	}

	vault := NewVaultKey()
	vault.Wipe()

	if *vault != (VaultKey{}) {
		t.Error("VaultKey.Wipe() left the key in memory")
	}
}

func TestAuthKeyIsCopy(t *testing.T) {
	master := derive(t, "correct horse", testParams("0123456789abcdef"))

	clear(master.AuthKey())

	if bytes.Equal(master.AuthKey(), make([]byte, KeySize)) {
		t.Error("changing the returned key changed the original")
	}
}
