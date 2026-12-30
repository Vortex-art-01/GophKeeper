// Package certgen выпускает самоподписанный сертификат TLS для установок, у
// которых нет сертификата от удостоверяющего центра: для разработки и для
// домашнего сервера.
//
// Такому сертификату никто не доверяет по умолчанию, поэтому его файл нужно
// передать клиентам: gophkeeper login --ca-cert server.crt.
package certgen

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	// CertFile — имя файла с сертификатом.
	CertFile = "server.crt"
	// KeyFile — имя файла с закрытым ключом.
	KeyFile = "server.key"
)

// maxSerial — граница серийных номеров: по RFC 5280 номер занимает не больше 20
// байт.
var maxSerial = new(big.Int).Lsh(big.NewInt(1), 128)

// ErrNoHosts возвращается, если не указано, для каких имён нужен сертификат.
var ErrNoHosts = errors.New("нужен хотя бы один адрес или имя сервера")

// Generate выпускает сертификат для имён и IP-адресов hosts и возвращает его и
// закрытый ключ в формате PEM.
func Generate(hosts []string, notBefore time.Time, validFor time.Duration) (certPEM, keyPEM []byte, err error) {
	if len(hosts) == 0 {
		return nil, nil, ErrNoHosts
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, nil, fmt.Errorf("generate key: %w", err)
	}

	serial, err := rand.Int(rand.Reader, maxSerial)
	if err != nil {
		return nil, nil, fmt.Errorf("generate serial number: %w", err)
	}

	template := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "GophKeeper"},
		NotBefore:    notBefore,
		NotAfter:     notBefore.Add(validFor),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageCertSign,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		// Сертификат подписывает сам себя: он и удостоверяющий центр, и
		// сертификат сервера.
		IsCA:                  true,
		BasicConstraintsValid: true,
	}

	for _, host := range hosts {
		if ip := net.ParseIP(host); ip != nil {
			template.IPAddresses = append(template.IPAddresses, ip)
		} else {
			template.DNSNames = append(template.DNSNames, host)
		}
	}

	cert, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, nil, fmt.Errorf("create certificate: %w", err)
	}

	rawKey, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return nil, nil, fmt.Errorf("encode key: %w", err)
	}

	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}),
		pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: rawKey}),
		nil
}

// Write сохраняет сертификат и ключ в каталог dir под именами [CertFile] и
// [KeyFile]. Существующие файлы он не перезаписывает: клиенты уже могут доверять
// прежнему сертификату.
func Write(dir string, certPEM, keyPEM []byte) (certPath, keyPath string, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", fmt.Errorf("create directory %s: %w", dir, err)
	}

	certPath, keyPath = filepath.Join(dir, CertFile), filepath.Join(dir, KeyFile)

	if err := writeNew(keyPath, keyPEM, 0o600); err != nil {
		return "", "", err
	}

	if err := writeNew(certPath, certPEM, 0o644); err != nil {
		return "", "", errors.Join(err, os.Remove(keyPath))
	}

	return certPath, keyPath, nil
}

// writeNew создаёт файл с указанным содержимым. Если файл уже есть, возвращает
// ошибку.
func writeNew(path string, data []byte, perm os.FileMode) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return fmt.Errorf("create file: %w", err)
	}

	if _, err := file.Write(data); err != nil {
		return errors.Join(fmt.Errorf("write %s: %w", path, err), file.Close())
	}

	if err := file.Close(); err != nil {
		return fmt.Errorf("close %s: %w", path, err)
	}

	return nil
}
