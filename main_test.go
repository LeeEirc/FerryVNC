package main

import (
	"bytes"
	"os"
	"strings"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/config"
	"github.com/LeeEirc/FerryVNC/internal/launch"
)

func TestStartupRequestLinks(t *testing.T) {
	never := func(string) (string, bool) {
		t.Fatal("normal startup and URL launches must not read environment credentials")
		return "", false
	}
	if r, err := startupRequest(nil, never); err != nil || r != (launch.Request{}) {
		t.Fatal("expected a normal device-center launch", err)
	}
	const link = "ferryvnc://alice@studio.local:5902"
	want := launch.Request{Profile: app.Profile{Host: "studio.local", Port: "5902", User: "alice", Files: true}}
	for _, args := range [][]string{{link}, {"--", link}} {
		if r, err := startupRequest(args, never); err != nil || r != want {
			t.Fatal("URL must launch a temporary profile", err)
		}
	}
	const wsLink = "ferryvnc://studio.local/websockify?transport=wss&username=alice"
	wsWant := launch.Request{Profile: app.Profile{
		Host: "studio.local", Port: "443", User: "alice", Files: true, Transport: "wss", WebPath: "/websockify",
	}}
	for _, args := range [][]string{{wsLink}, {"--", wsLink}} {
		if r, err := startupRequest(args, never); err != nil || r != wsWant {
			t.Fatal("expected a WebSocket profile without credentials", err)
		}
	}
	const kasmLink = "ferryvnc://alice@studio.local?transport=kasmvnc"
	kasmWant := launch.Request{Profile: app.Profile{
		Host: "studio.local", Port: "443", User: "alice", Transport: "kasmvnc", WebPath: "/websockify",
	}}
	if r, err := startupRequest([]string{"--", kasmLink}, never); err != nil || r != kasmWant {
		t.Fatal("expected a KasmVNC profile without credentials", err)
	}
	for i, args := range [][]string{
		{"--"}, {"--", "studio.local"}, {"--", "--device=studio"},
		{"--", link, "--password=secret"}, {"--", link, "--device", "studio"},
		{"--", link, "--accept-tlsvnc"}, {"--", link + "?accept-tlsvnc=true"},
		{"--", "ferryvnc://alice:secret@studio.local"}, {"--", "ferryvnc://host?password=secret"},
		{"--", "wss://studio.local/websockify"}, {"--", wsLink + "&token=secret"},
		{"--", wsLink, "--password=secret"}, {"--", wsLink, "--accept-tlsvnc"},
		{"--", "kasmvnc://studio.local"}, {"--", kasmLink + "&password=secret"},
		{"--", kasmLink + "&ca-file=secret.pem"}, {"--", wsLink, "--ca-file=secret.pem"},
	} {
		r, err := startupRequest(args, never)
		if err == nil || strings.Contains(err.Error(), "secret") || r != (launch.Request{}) {
			t.Errorf("invalid protocol launch %d accepted or disclosed input", i)
		}
	}
}

func TestStartupRequestSavedDevice(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	saved := app.Profile{
		ID: "studio-id", Name: "工作室", Host: "studio.local", Port: "5902", User: "alice",
		RememberPassword: true, TLS: true, ViewOnly: true, LastConnected: 1,
	}
	web := app.Profile{ID: "web-id", Name: "Web", Host: "studio.local", Port: "443", Transport: "wss", WebPath: "/desk%2F1"}
	kasm := app.Profile{ID: "kasm-id", Host: "studio.local", Port: "6901", Transport: "kasmvnc", WebPath: "/websockify"}
	if err := app.SaveProfiles([]app.Profile{saved, web, kasm}); err != nil {
		t.Fatal(err)
	}
	path, err := config.Path(app.FavoritesFile)
	if err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if r, err := startupRequest([]string{"--device", saved.Name}, nil); err != nil || r != (launch.Request{Profile: saved}) {
		t.Fatal("did not reuse the saved login and session settings", err)
	}
	if r, err := startupRequest([]string{"--device", web.ID}, nil); err != nil || r != (launch.Request{Profile: web}) {
		t.Fatal("saved WebSocket transport or path changed", err)
	}
	if r, err := startupRequest([]string{"--device", kasm.ID}, nil); err != nil || r != (launch.Request{Profile: kasm}) {
		t.Fatal("saved KasmVNC profile changed", err)
	}
	if r, err := startupRequest([]string{"--device", kasm.ID, "--accept-tlsvnc"}, nil); err == nil || r != (launch.Request{}) {
		t.Fatal("KasmVNC must not accept TLSVNC consent")
	}
	if r, err := startupRequest([]string{"--device", saved.ID, "--accept-tlsvnc"}, nil); err != nil ||
		r != (launch.Request{Profile: saved, AcceptTLSVNC: true}) {
		t.Fatal("TLSVNC consent must preserve the device's strict TLS setting", err)
	}
	t.Setenv("FERRYVNC_PASSWORD", "from-env")
	for _, tc := range []struct {
		args     []string
		password string
	}{
		{[]string{"--device", saved.ID}, "from-env"},
		{[]string{"--device", saved.Name, "--password", "once"}, "once"},
		{[]string{"--device", saved.ID, "--password="}, ""},
	} {
		r, err := startupRequest(tc.args, os.LookupEnv)
		want := saved
		want.RememberPassword = false
		if err != nil || r != (launch.Request{Profile: want, Password: tc.password, HasPassword: true}) {
			t.Fatal("expected a session-only credential override", err)
		}
	}
	if r, err := startupRequest([]string{"--device", "missing"}, os.LookupEnv); err == nil || r != (launch.Request{}) {
		t.Fatal("unresolved device returned a launch request")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("launch modified the saved profile", err)
	}
}
