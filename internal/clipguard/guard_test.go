package clipguard

import (
	"os"
	"testing"
)

func TestVisibilityLifetime(t *testing.T) {
	cache := t.TempDir()
	join := func() *Guard {
		t.Helper()
		g, err := Open(cache, true)
		if err != nil {
			t.Fatal(err)
		}
		return g
	}
	first := join()
	defer first.Close()
	check := func(open, visible bool) string {
		t.Helper()
		p, err := first.Peers()
		if err != nil || p.Open != open || p.Visible != visible {
			t.Fatalf("peers open=%t visible=%t, want %t %t, err=%v", p.Open, p.Visible, open, visible, err)
		}
		return p.Epoch
	}
	check(false, false)
	second := join()
	defer second.Close()
	token := check(true, true)
	if err := second.SetVisible(false); err != nil {
		t.Fatal(err)
	}
	if check(true, false) != token {
		t.Fatal("minimizing the second window invalidated the visibility token")
	}
	third := join()
	seen := check(true, true)
	third.Close()
	if check(true, false) != seen {
		t.Fatal("closing a session changed its last visibility token")
	}
	reused := join()
	if reused.slot.Name() != third.slot.Name() {
		t.Error("a closed slot was not reused")
	}
	reused.Close()
	if check(true, false) == seen {
		t.Fatal("a short-lived session between polls was invisible")
	}
	if err := second.SetVisible(true); err != nil {
		t.Fatal(err)
	}
	check(true, true)
}

func TestUnavailableDirectory(t *testing.T) {
	if _, err := Open("", true); err == nil {
		t.Fatal("opened a slot without an application cache directory")
	}
	file := t.TempDir() + "/file"
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(file, false); err == nil {
		t.Fatal("opened an unusable cache directory")
	}
}
