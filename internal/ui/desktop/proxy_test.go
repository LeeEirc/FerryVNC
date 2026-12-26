package desktop

import (
	"bytes"
	"os"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/config"
	"github.com/LeeEirc/FerryVNC/internal/proxy"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestProxyForm(t *testing.T) {
	a := startUI(t, newConnectionRoot)
	a.Press("id:advanced")
	if a.Exists("id:proxy-host") {
		t.Fatal("a new connection should be direct")
	}
	a.Press("id:proxy-ssh")
	a.Type("id:host", "127.0.0.1")
	a.Type("id:proxy-host", "gateway.example")
	a.Type("id:proxy-user", "viewer")
	a.Type("id:proxy-key", "~/.ssh/id_ed25519")
	a.Type("id:proxy-password", "key-secret")
	if a.Find("id:proxy-port").Text != "22" {
		t.Fatal("wrong SSH port")
	}
	if nsgotest.Target() != "" {
		a.Screenshot("proxy-ssh")
	}
	a.Clear("id:proxy-key")
	if a.Find("id:proxy-password").Text != "" {
		t.Fatal("key passphrase became an SSH login password")
	}
	a.Type("id:proxy-password", "login-secret")
	a.Press("id:proxy-socks5")
	if a.Find("id:proxy-port").Text != "1080" || a.Exists("id:proxy-key") ||
		a.Find("id:proxy-password").Text != "" || a.Find("id:proxy-user").Text != "" {
		t.Fatal("switching modes retained SSH credentials or port")
	}
	a.Press("id:advanced")
	if !a.Exists("role:button 高级选项 · SOCKS5") {
		t.Fatal("proxy is hidden when collapsed")
	}
	a.Press("id:connect")
	if !a.Exists("id:error") {
		t.Fatal("an incomplete proxy configuration must block dialing")
	}
	a.Press("id:new")
	a.Press("id:advanced")
	if a.Exists("id:proxy-host") {
		t.Fatal("new connection kept proxy")
	}
}

func TestProxyFavorites(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("use a temporary favorites folder in the headless process")
	}
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
	a := startUI(t, newConnectionRoot)
	a.Type("id:host", "localhost")
	a.Type("id:password", "desktop-secret")
	a.Press("id:advanced")
	a.Press("id:proxy-ssh")
	a.Type("id:proxy-host", "gateway.example")
	a.Type("id:proxy-user", "viewer")
	a.Type("id:proxy-key", "~/.ssh/id_ed25519")
	a.Type("id:proxy-password", "key-secret")
	a.Press("id:favorite")
	want := proxy.Config{Kind: proxy.SSH, Host: "gateway.example", Port: "22", User: "viewer", KeyFile: "~/.ssh/id_ed25519"}
	saved, err := app.LoadProfiles()
	if err != nil || len(saved) != 1 || saved[0].Proxy != want {
		t.Fatal(saved, err)
	}
	name, err := config.Path(app.FavoritesFile)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(name)
	if err != nil || bytes.Contains(b, []byte("secret")) {
		t.Fatal("secret in favorites or unreadable file", err)
	}
	a.Press("id:new")
	a.Press("id:show-favorites")
	a.Press("role:button localhost:5900")
	a.Press("id:detail-connect")
	if a.Find("id:proxy-key").Text != want.KeyFile || a.Find("id:proxy-password").Text != "" {
		t.Fatal("proxy was not restored without secrets")
	}
	removeSavedDevice(a)
	if saved, err := app.LoadProfiles(); err != nil || len(saved) != 0 {
		t.Fatal("favorite no longer matches original settings", err)
	}
}
