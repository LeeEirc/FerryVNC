package rfb

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDiagnosticsExcludeServerReason(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	server.SetDeadline(time.Now().Add(3 * time.Second))
	var reports []Diagnostics
	var progress []string
	result := make(chan error, 1)
	go func() {
		_, err := NewConn(t.Context(), client, &Config{
			Password: vectorPassword,
			Report:   func(d Diagnostics) { reports = append(reports, d) },
			Progress: func(message string) { progress = append(progress, message) },
		})
		result <- err
	}()
	banner := []byte("RFB 003.008\n")
	authStep(t, server, banner, banner)
	authStep(t, server, []byte{2, 2, 20}, []byte{2})
	checkVNCVector(t, server)
	const reason = "private server message"
	msg := binary.BigEndian.AppendUint32([]byte{0, 0, 0, 1}, uint32(len(reason)))
	authStep(t, server, append(msg, reason...), nil)
	if err := <-result; !errors.Is(err, ErrAuth) || !strings.Contains(err.Error(), reason) {
		t.Fatal("expected failure from server")
	}
	if len(reports) != 1 || strings.Contains(fmt.Sprint(reports), reason) {
		t.Fatal("diagnostic callback must produce a single sanitized report")
	}
	if !slices.Equal(progress, []string{"正在协商协议…", "正在进行身份认证…"}) {
		t.Fatalf("login failure on an existing socket reported unexpected stages: %v", progress)
	}
	d := reports[0]
	if d.Stage != "登录认证" || d.Failure == "" || d.Negotiated.SecurityType != secVNC || !slices.Equal(d.Offered, []uint32{2, 20}) {
		t.Fatalf("unexpected login report %+v", d)
	}
}
