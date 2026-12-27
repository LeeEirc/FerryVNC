package desktop

import (
	"strings"
	"testing"
	"time"

	"github.com/LeeEirc/FerryVNC/internal/rfb"
	"github.com/LeeEirc/FerryVNC/internal/testpeer"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestProtocolDiagnostics(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Type("id:user", "private-user")
	a.Type("id:password", "private-pass")
	a.Press("id:connect")
	testpeer.Accept(t, ln, 6)
	a.WaitFor("id:session-info", 3*time.Second)
	before := a.Find("id:viewport-y").Frame
	withSessionInfo(a, func() {
		if a.Exists("id:protocol-report") {
			t.Fatal("diagnostics must be collapsed initially")
		}
		a.Press("id:protocol-diagnostics")
		if a.Exists("id:protocol-report") || a.Exists("id:frame-report") ||
			a.Find("id:protocol").Text != "RFB 3.3 · UltraVNC" || a.Find("id:authentication").Text != "无认证" ||
			a.Find("id:encryption").Text != "未加密" || !a.Exists("id:frame-encoding") || !a.Exists("id:frame-update") {
			t.Fatal("expected compact diagnostic rows with both sections closed", a.Dump())
		}
		if nsgotest.Target() != "" {
			a.Screenshot("protocol-diagnostics")
		}
		a.Press("id:negotiation-details")
		report := a.Find("id:protocol-report").Text
		if a.Exists("id:frame-report") || strings.Contains(report, "RA2") || strings.Count(report, "\n") > 4 {
			t.Fatal("details should only include relevant capabilities", report)
		}
		for _, line := range []string{"3.6 → 3.3", "服务端", "无认证 (1)", "本次选择", "自动协商", "UltraVNC 文件传输"} {
			if !strings.Contains(report, line) {
				t.Fatalf("missing %q in %q", line, report)
			}
		}
		if strings.Contains(report, ln.Addr().String()) || strings.Contains(report, "private-") {
			t.Fatal("private connection details in report")
		}
		if nsgotest.Target() != "" {
			a.Screenshot("negotiation-details")
		}
		a.Press("id:protocol-diagnostics")
		a.Press("id:protocol-diagnostics")
		if a.Exists("id:protocol-report") {
			t.Fatal("returning should reset detail expansion")
		}
		a.Press("id:protocol-diagnostics")
		if a.Exists("id:protocol-report") || !a.Exists("id:authentication") || a.Find("id:viewport-y").Frame != before {
			t.Fatal("failed to return to the unchanged session")
		}
	})
}

func TestProtocolDiagnosticFailure(t *testing.T) {
	a, ln := mockLogin(t)
	defer ln.Close()
	a.Press("id:advanced")
	a.Press("id:tls")
	a.Press("id:connect")
	nc, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer nc.Close()
	nc.SetDeadline(time.Now().Add(5 * time.Second))
	p := testpeer.New(t, nc)
	p.Send([]byte("RFB 003.008\n"))
	p.Want([]byte("RFB 003.008\n"))
	p.Send([]byte{1, 17})
	p.Want([]byte{17})
	p.Send([]byte{255, 255, 255, 255, 2, 19, 114})
	p.Want([]byte{19})
	p.Send([]byte{0, 2})
	p.Want([]byte{0, 2})
	p.Send([]byte{0, 2, 0, 0, 1, 2, 0, 0, 1, 3})
	a.WaitFor("id:error", 3*time.Second)
	if a.Exists("id:protocol-report") {
		t.Fatal("unexpected expanded report")
	}
	a.ScrollIntoView("id:protocol-diagnostics")
	a.Press("id:protocol-diagnostics")
	report := a.Find("id:protocol-report").Text
	for _, line := range []string{"没有符合当前设置", "UltraVNC (17)", "AuthContinue", "SecureVNCPlugin (114)", "TLSVNC (258)", "TLSPlain (259)", "严格 TLS", "X509Plain"} {
		if !strings.Contains(report, line) {
			t.Fatalf("missing %q in %q", line, report)
		}
	}
	if strings.Contains(report, "本次选择") {
		t.Fatal("reported an unselected method")
	}
	if nsgotest.Target() != "" {
		a.ScrollIntoView("id:protocol-report")
		a.Screenshot("protocol-failure")
	}
	a.ScrollIntoView("id:new")
	a.Press("id:new")
	if a.Exists("id:protocol-diagnostics") {
		t.Fatal("stale diagnostics on a new connection")
	}
}

func TestUnencryptedFallback(t *testing.T) {
	skipped := rfb.Diagnostics{MissingAnonymousTLS: true, Failure: "重拨"}
	for _, tc := range []struct {
		name string
		n    rfb.Negotiation
		warn bool
	}{
		{"noSelection", rfb.Negotiation{}, false},
		{"directVNC", rfb.Negotiation{SecurityType: 2}, true},
		{"tight", rfb.Negotiation{Tight: true, SecurityType: 2}, true},
		{"nestedNone", rfb.Negotiation{VeNCrypt: true, SecurityType: 1}, true},
		{"nestedVNC", rfb.Negotiation{VeNCrypt: true, SecurityType: 2}, true},
		{"tlsVNC", rfb.Negotiation{VeNCrypt: true, SecurityType: 258}, false},
		{"x509Plain", rfb.Negotiation{VeNCrypt: true, SecurityType: 262}, false},
		{"ra2", rfb.Negotiation{SecurityType: 5}, false},
		{"ra2ne", rfb.Negotiation{SecurityType: 6}, true},
	} {
		final := rfb.Diagnostics{Negotiated: tc.n}
		if unencryptedFallback([]rfb.Diagnostics{final}) || unencryptedFallback([]rfb.Diagnostics{skipped, final}) != tc.warn {
			t.Errorf("%s incorrect warning for ordinary login or redial", tc.name)
		}
		final.MissingAnonymousTLS = true
		if unencryptedFallback([]rfb.Diagnostics{final}) != tc.warn {
			t.Errorf("%s incorrect warning for single handshake", tc.name)
		}
		final.Failure = "登录未通过"
		if unencryptedFallback([]rfb.Diagnostics{final}) {
			t.Errorf("%s reported an active desktop after failed login", tc.name)
		}
	}
}

func TestProtocolDiagnosticNames(t *testing.T) {
	reports := []rfb.Diagnostics{
		{Stage: "VeNCrypt", VeNCrypt: []uint32{256}, MissingAnonymousTLS: true},
		{Stage: "Tight", Tight: []uint32{129, 999}},
	}
	s := formatDiagnostic(reports, rfb.AuthTight, false)
	for _, name := range []string{"第 1 次", "第 2 次", "GnuTLS", "UnixLogin (129)", "类型 999", "Plain (256)"} {
		if !strings.Contains(s, name) {
			t.Fatalf("missing %q in %q", name, s)
		}
	}
	if strings.Contains(s, "RA2_256") || !strings.Contains(offerNames(nil, true), "免认证") {
		t.Fatal("incorrect Tight capability names")
	}
	if got := offerNames(make([]uint32, 4096), true); !strings.Contains(got, "共 4096 项") || len(got) > 512 {
		t.Fatal("unbounded list of authentication methods")
	}
}
