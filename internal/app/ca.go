package app

import (
	"bytes"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"os"

	"github.com/LeeEirc/FerryVNC/internal/webvnc"
)

const maxCABytes = 256 << 10

// ImportCA keeps just the selected public CA certificate. A future file
// replacement must not silently change the trust settings of a saved login.
func ImportCA(path string) (string, error) {
	unreadable := errors.New("无法读取 CA 证书，请选择可读的证书文件")
	stat, err := os.Stat(path)
	if err != nil || !stat.Mode().IsRegular() || stat.Size() > maxCABytes {
		return "", unreadable
	}
	f, err := os.Open(path)
	if err != nil {
		return "", unreadable
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxCABytes+1))
	if err != nil || len(data) > maxCABytes {
		return "", unreadable
	}
	cert, err := parseCA(data)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw})), nil
}

func parseCA(data []byte) (*x509.Certificate, error) {
	invalid := errors.New("请选择单张有效的 PEM 或 DER 格式 CA 证书")
	if block, rest := pem.Decode(data); block != nil {
		if block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
			return nil, invalid
		}
		data = block.Bytes
	}
	cert, err := x509.ParseCertificate(data)
	if err != nil || !cert.IsCA || (cert.KeyUsage != 0 && cert.KeyUsage&x509.KeyUsageCertSign == 0) {
		return nil, invalid
	}
	return cert, nil
}

func (p Profile) customCA() (*x509.Certificate, error) {
	if p.CAPEM == "" {
		return nil, nil
	}
	if !p.TLS && p.Transport != "wss" && p.Transport != webvnc.KasmVNC {
		return nil, errors.New("使用自定义 CA 时必须启用严格 TLS")
	}
	return parseCA([]byte(p.CAPEM))
}

func (p Profile) CAName() string {
	cert, err := p.customCA()
	if err != nil || cert == nil {
		return "无效的 CA 证书"
	}
	if cert.Subject.CommonName != "" {
		return cert.Subject.CommonName
	}
	return cert.Subject.String()
}

func (p Profile) tlsConfig() (*tls.Config, error) {
	cert, err := p.customCA()
	if err != nil || cert == nil {
		return nil, err
	}
	roots, err := x509.SystemCertPool()
	if err != nil {
		return nil, errors.New("无法加载系统受信任的证书")
	}
	roots.AddCert(cert)
	return &tls.Config{RootCAs: roots}, nil
}
