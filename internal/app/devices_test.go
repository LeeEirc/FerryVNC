package app

import (
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/config"
)

func temporaryDeviceConfig(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "AppData"} {
		t.Setenv(key, dir)
	}
}

func TestDeviceMigration(t *testing.T) {
	temporaryDeviceConfig(t)
	seed := json.RawMessage(`[
		{"Host":"studio","Port":"5900","Name":"  工作室  ","RememberPassword":true,"Extra":{"level":4}},
		{"Host":"studio","Port":"5900","Name":"  工作室  "},
		{"ID":"existing","Host":"build","Port":"5900","LastConnected":123},
		{"ID":"existing","Host":"copy","Port":"5900"}
	]`)
	if err := config.Save(FavoritesFile, seed); err != nil {
		t.Fatal(err)
	}
	got, err := LoadProfiles()
	if err != nil || len(got) != 4 {
		t.Fatal("load mixed catalog", err)
	}
	seen := map[string]bool{}
	for i, p := range got {
		if p.ID == "" || seen[p.ID] || p.Starred != (i < 2) {
			t.Fatal("incorrect identity or star", p)
		}
		seen[p.ID] = true
	}
	if got[0].Name != "工作室" || !got[0].RememberPassword || got[2].ID != "existing" || got[2].LastConnected != 123 {
		t.Fatal("migration lost saved settings or metadata")
	}
	var rows []struct {
		ID, Name string
		Extra    struct{ Level int }
	}
	if err := config.Load(FavoritesFile, &rows); err != nil || len(rows) != 4 ||
		rows[0].ID != got[0].ID || rows[0].Name != "  工作室  " || rows[0].Extra.Level != 4 {
		t.Fatal("migration changed unrelated fields", err)
	}
	if again, err := LoadProfiles(); err != nil || !slices.Equal(again, got) {
		t.Fatal("migration must be idempotent", err)
	}
	got[0].Starred, got[0].LastConnected = false, 456
	if err := SaveProfiles(got); err != nil {
		t.Fatal(err)
	}
	if again, err := LoadProfiles(); err != nil || !slices.Equal(again, got) {
		t.Fatal("reopening restored a removed star or lost recency", err)
	}
}

func TestDeviceMigrationRejectsDamagedFile(t *testing.T) {
	temporaryDeviceConfig(t)
	if err := SaveProfiles(nil); err != nil {
		t.Fatal(err)
	}
	path, err := config.Path(FavoritesFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, damaged := range []string{`[{"Host":"studio"},null]`, `[{"Host":"studio"},{"Port":5900}]`, `[{"Host":`} {
		if err := os.WriteFile(path, []byte(damaged), 0600); err != nil {
			t.Fatal(err)
		}
		if got, err := LoadProfiles(); err == nil || len(got) != 0 {
			t.Fatal("partial device catalog returned", got, err)
		}
		if b, err := os.ReadFile(path); err != nil || string(b) != damaged {
			t.Fatal("failed migration replaced the original file", err)
		}
	}
}

func TestDeviceIdentity(t *testing.T) {
	p := Profile{Host: "studio", Port: "5900"}
	list, err := ChangeFavorite(nil, nil, &p)
	if err != nil || len(list) != 1 || list[0].ID == "" || list[0].Starred || p.ID != "" {
		t.Fatal("missing device ID or mutated draft", err)
	}
	before := list[0]
	list[0].Starred, list[0].LastConnected = true, 123
	duplicate := p
	duplicate.ID, duplicate.RememberPassword = "different", true
	if _, err := ChangeFavorite(list, nil, &duplicate); err == nil {
		t.Fatal("metadata permitted a duplicate")
	}
	if _, err := ChangeFavorite(list, &duplicate, nil); err == nil {
		t.Fatal("a stale ID must not target a different device with matching settings")
	}
	duplicate.Name = "新名称"
	edited, err := ChangeFavorite(list, &before, &duplicate)
	if err != nil || len(edited) != 1 || edited[0].ID != before.ID || edited[0].LastConnected != 123 ||
		!edited[0].Starred || !edited[0].RememberPassword || edited[0].Name != duplicate.Name || list[0].Name != "" {
		t.Fatal("editing lost device metadata or changed the original catalog", err)
	}
	if edited[0].ReviewKey() != p.ReviewKey() || !edited[0].SameLogin(p) {
		t.Fatal("device metadata changed a file review or password key")
	}
	if after, err := ChangeFavorite(edited, &before, nil); err != nil || len(after) != 0 {
		t.Fatal("removal should use the device ID", err)
	}
}

func TestDeviceRecentLogin(t *testing.T) {
	saved := Profile{ID: "studio", Starred: true, Host: "studio", Port: "5900", LastConnected: 123}
	for _, tc := range []struct {
		name string
		edit func(*Profile)
		want int64
	}{
		{"rename", func(p *Profile) { p.Name = "work" }, 123},
		{"preferences", func(p *Profile) { p.ViewOnly = true }, 123},
		{"host", func(p *Profile) { p.Host = "build" }, 0},
		{"port", func(p *Profile) { p.Port = "5901" }, 0},
		{"account", func(p *Profile) { p.User = "viewer" }, 0},
		{"transport", func(p *Profile) { p.Transport = "wss" }, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			draft := saved
			tc.edit(&draft)
			list, err := ChangeFavorite([]Profile{saved}, &saved, &draft)
			if err != nil {
				t.Fatal(err)
			}
			if got := list[0]; got.LastConnected != tc.want || got.ID != saved.ID || !got.Starred {
				t.Fatalf("unexpected device metadata after edit: %+v", got)
			}
		})
	}
}

func TestDevices(t *testing.T) {
	a := Profile{Name: "工作室", Host: "studio", Port: "5900", Starred: true, LastConnected: 1}
	b := Profile{Name: "Test", Host: "::1", Port: "5901", User: "Alice", LastConnected: 3}
	c := Profile{Name: "Build", Host: "build", Port: "5902", LastConnected: 3, Starred: true}
	d := Profile{Name: "Test Lab", Host: "lab", Port: "5900", Starred: true}
	all := []Profile{a, b, c, d}
	for _, tc := range []struct {
		section DeviceSection
		query   string
		want    []Profile
	}{
		{AllDevices, " ", all},
		{AllDevices, "作室", []Profile{a}},
		{AllDevices, "  tEsT ", []Profile{b, d}},
		{AllDevices, "STUDIO:5900", []Profile{a}},
		{AllDevices, "[::1]:5901", []Profile{b}},
		{StarredDevices, "", []Profile{a, c, d}},
		{StarredDevices, "test", []Profile{d}},
		{RecentDevices, "", []Profile{b, c, a}},
		{RecentDevices, "alice", []Profile{b}},
		{RecentDevices, "Lab", nil},
	} {
		got := Devices(all, tc.section, tc.query)
		if !slices.Equal(got, tc.want) {
			t.Fatalf("section %d, query %q: %v", tc.section, tc.query, got)
		}
		if len(got) > 0 {
			got[0].Name = "changed"
		}
		if !slices.Equal(all, []Profile{a, b, c, d}) {
			t.Fatal("a filtered view modified the library")
		}
	}
}

func TestDeviceViewPreference(t *testing.T) {
	temporaryDeviceConfig(t)
	if list, err := LoadListView(); list || err != nil {
		t.Fatal("missing preference should default to cards", err)
	}
	for _, want := range []bool{true, false} {
		if err := SaveListView(want); err != nil {
			t.Fatal(err)
		}
		if list, err := LoadListView(); list != want || err != nil {
			t.Fatal("list view preference", list, err)
		}
	}
}
