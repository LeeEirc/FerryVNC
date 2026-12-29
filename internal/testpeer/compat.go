package testpeer

import (
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// CompatTarget describes one of the fixed SSH forwards created by
// scripts/test-vnc-compat.sh. Never use arbitrary addresses for input tests.
type CompatTarget struct {
	Name, Address, User, Auth string
	CAFile                    string
	RA2Key                    [32]byte
}

type CompatLab struct {
	Dir, Password string
	Targets       []CompatTarget
}

func DesktopLab(t *testing.T) CompatLab {
	t.Helper()
	dir := os.Getenv("FERRY_COMPAT_LAB")
	if dir == "" {
		t.Skip("requires the isolated desktop compatibility lab")
	}
	password, err := os.ReadFile(filepath.Join(dir, "password"))
	if err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(dir, "lab-ca.pem")
	return CompatLab{Dir: dir, Password: strings.TrimSpace(string(password)), Targets: []CompatTarget{
		{Name: "krfb", Address: "127.0.0.1:19591", Auth: "VNC 密码"},
		{Name: "x0vncserver", Address: "127.0.0.1:19592", Auth: "X509VNC", CAFile: ca},
		{Name: "wayvnc", Address: "127.0.0.1:19593", User: "ferry", Auth: "X509Plain", CAFile: ca},
		{Name: "wayvnc-rsa", Address: "127.0.0.1:19594", User: "ferry", Auth: "RA2_256", RA2Key: labRSAKey(t, dir)},
	}}
}

// Compute the RFB fingerprint independently from the public key copied over
// SSH. Never use a key received over the connection as its own trust anchor.
func labRSAKey(t *testing.T, dir string) [32]byte {
	t.Helper()
	der, err := os.ReadFile(filepath.Join(dir, "wayvnc.der"))
	if err != nil {
		t.Fatal(err)
	}
	pub, err := x509.ParsePKIXPublicKey(der)
	key, ok := pub.(*rsa.PublicKey)
	if err != nil || !ok || key.N.BitLen() != 2048 {
		t.Fatal("expected the lab's 2048-bit RSA public key")
	}
	wire := make([]byte, 4+2*key.Size())
	binary.BigEndian.PutUint32(wire, uint32(key.N.BitLen()))
	key.N.FillBytes(wire[4 : 4+key.Size()])
	big.NewInt(int64(key.E)).FillBytes(wire[4+key.Size():])
	return sha256.Sum256(wire)
}
