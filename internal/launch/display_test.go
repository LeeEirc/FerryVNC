package launch

import (
	"strings"
	"testing"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/display"
)

func TestDisplayOptions(t *testing.T) {
	want := display.Preferences{Quality: display.Smooth, MaxFPS: 24, Encoding: "zrle"}
	for _, args := range [][]string{
		{"--quality=smooth", "host", "--max-fps", "24", "--encoding=zrle"},
		{"--host", "host", "--encoding", "zrle", "--quality", "smooth", "--max-fps=24"},
		{"wss://host/websockify?quality=service&signature=a%2Bb", "--quality", "smooth", "--max-fps=24", "--encoding", "zrle"},
		{"--protocol", "kasmvnc", "https://host", "--encoding=zrle", "--max-fps=24", "--quality=smooth"},
		{"ferryvnc://host?quality=smooth&encoding=zrle&max-fps=24"},
		{"ferryvnc://user@host/websockify?transport=wss&quality=smooth&encoding=zrle&max-fps=24"},
		{"ferryvnc://host?transport=kasmvnc&username=user&encoding=zrle&max-fps=24&quality=smooth"},
	} {
		r, err := Parse(args, func(string) (string, bool) { return "temporary", true })
		if err != nil || r.Profile.Display != want {
			t.Fatalf("Parse(%q) display %+v, %v", args, r.Profile.Display, err)
		}
		_, opt, err := r.Profile.Connection("", "")
		if err != nil || opt.Display != want {
			t.Fatalf("Connection(%q) display %+v, %v", args, opt.Display, err)
		}
		if len(args) == 1 && (r.HasPassword || r.Profile.WebQuery != "") {
			t.Fatal("scheme received credentials or forwarded its query")
		}
		if strings.HasPrefix(args[0], "wss://") && r.Profile.WebQuery != "quality=service&signature=a%2Bb" {
			t.Fatal("CLI gateway query was changed")
		}
	}
}

func TestDeviceDisplayOverrides(t *testing.T) {
	base := app.Profile{ID: "stable", Name: "Studio", Host: "host", Port: "5900", RememberPassword: true,
		Display: display.Preferences{Quality: display.HighDefinition, MaxFPS: 20, Encoding: "raw"}}
	devices := []app.Profile{base}
	for _, tc := range []struct {
		args []string
		want display.Preferences
	}{
		{[]string{"--device", "stable"}, base.Display},
		{[]string{"--device", "Studio", "--max-fps=13"}, display.Preferences{Quality: display.HighDefinition, MaxFPS: 13, Encoding: "raw"}},
		{[]string{"--quality", "saver", "--device", "Studio", "--encoding=auto"}, display.Preferences{Quality: display.DataSaver, MaxFPS: 20}},
		{[]string{"--device=stable", "--max-fps", "auto", "--encoding=tight"}, display.Preferences{Quality: display.HighDefinition, Encoding: "tight"}},
		{[]string{"--device", "Studio", "--quality=auto", "--max-fps=auto", "--encoding=auto"}, display.Preferences{}},
	} {
		r, err := Parse(tc.args, nil)
		if err != nil {
			t.Fatal(err)
		}
		got, err := r.Resolve(devices)
		want := base
		want.Display = tc.want
		if err != nil || got != want || devices[0] != base {
			t.Fatalf("%q: unexpected override or mutation, display %+v, %v", tc.args, got.Display, err)
		}
	}
}

func TestInvalidDisplayOptions(t *testing.T) {
	for _, pair := range []string{"quality=", "quality=private", "encoding=", "encoding=private", "max-fps=", "max-fps=0", "max-fps=-1", "max-fps=61", "max-fps=2.5", "max-fps=000", "max-fps=+1", "max-fps=999999999999999999999999"} {
		for _, args := range [][]string{{"host", "--" + pair}, {"--device=Studio", "--" + pair}, {"ferryvnc://host?" + pair}} {
			_, err := Parse(args, func(string) (string, bool) { t.Fatal("looked up a password before validation"); return "", false })
			if err == nil || strings.Contains(err.Error(), "private") {
				t.Errorf("invalid option %q: %v", args, err)
			}
		}
	}
	for _, pair := range []string{"quality=hd", "max-fps=24", "encoding=raw"} {
		for _, args := range [][]string{{"host", "--" + pair, "--" + pair}, {"ferryvnc://host?" + pair + "&" + pair}} {
			if _, err := Parse(args, nil); err == nil {
				t.Errorf("accepted duplicate %q", args)
			}
		}
	}
}

func TestVideoEncodingLaunch(t *testing.T) {
	for _, args := range [][]string{
		{"host", "--encoding", "h264"},
		{"ferryvnc://host?encoding=h264"},
		{"ferryvnc://host/websockify?transport=kasmvnc&encoding=h264"},
		{"kasmvnc://host", "--encoding=h264"},
	} {
		r, err := Parse(args, nil)
		if err != nil || r.Profile.Display.Encoding != "h264" || r.Profile.WebQuery != "" {
			t.Fatalf("lost local H.264 preference: %q, %v", args, err)
		}
	}
}
