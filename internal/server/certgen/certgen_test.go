package certgen_test

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Vortex-art-01/GophKeeper/internal/server/certgen"
)

var now = time.Date(2026, time.December, 28, 12, 0, 0, 0, time.UTC)

func TestGenerate(t *testing.T) {
	certPEM, keyPEM, err := certgen.Generate([]string{"keeper.example.com", "192.168.1.10"}, now, 24*time.Hour)
	if err != nil {
		t.Fatalf("Generate() returned error: %v", err)
	}

	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatalf("the certificate does not match the key: %v", err)
	}

	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(certPEM) {
		t.Fatal("the certificate cannot be used as a trusted root")
	}

	tests := []struct {
		name  string
		host  string
		at    time.Time
		valid bool
	}{
		{name: "имя", host: "keeper.example.com", at: now, valid: true},
		{name: "адрес", host: "192.168.1.10", at: now.Add(24 * time.Hour), valid: true},
		{name: "другое имя", host: "example.com", at: now},
		{name: "истёк", host: "keeper.example.com", at: now.Add(25 * time.Hour)},
		{name: "ещё не действует", host: "keeper.example.com", at: now.Add(-time.Hour)},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := pair.Leaf.Verify(x509.VerifyOptions{DNSName: tt.host, Roots: roots, CurrentTime: tt.at})
			if (err == nil) != tt.valid {
				t.Errorf("Verify() error = %v, want valid = %v", err, tt.valid)
			}
		})
	}
}

func TestGenerateWithoutHosts(t *testing.T) {
	if _, _, err := certgen.Generate(nil, now, time.Hour); !errors.Is(err, certgen.ErrNoHosts) {
		t.Errorf("Generate() error = %v, want ErrNoHosts", err)
	}
}

func TestWrite(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "certs")

	certPath, keyPath, err := certgen.Write(dir, []byte("cert"), []byte("key"))
	if err != nil {
		t.Fatalf("Write() returned error: %v", err)
	}

	for path, want := range map[string]string{certPath: "cert", keyPath: "key"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Errorf("%s contains %q, %v, want %q", path, got, err, want)
		}
	}

	if _, _, err := certgen.Write(dir, []byte("new cert"), []byte("new key")); !errors.Is(err, os.ErrExist) {
		t.Errorf("Write() over existing files: error = %v, want ErrExist", err)
	}

	if got, err := os.ReadFile(certPath); err != nil || string(got) != "cert" {
		t.Errorf("the existing certificate was changed to %q, %v", got, err)
	}
}

// Если сертификат на месте, а ключа нет, новый ключ к нему не подойдёт, поэтому
// не должно появиться ни одного файла.
func TestWriteLeavesNoOrphanKey(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, certgen.CertFile), []byte("old"), 0o600); err != nil {
		t.Fatalf("failed to write file: %v", err)
	}

	if _, _, err := certgen.Write(dir, []byte("cert"), []byte("key")); !errors.Is(err, os.ErrExist) {
		t.Errorf("Write() error = %v, want ErrExist", err)
	}

	if _, err := os.Stat(filepath.Join(dir, certgen.KeyFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("an orphan key was left behind, error = %v", err)
	}
}

func TestWriteReportsUnusableDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatalf("failed to write file: %v", err)
	}

	if _, _, err := certgen.Write(file, []byte("cert"), []byte("key")); err == nil {
		t.Error("Write() accepted a file instead of a directory")
	}
}
