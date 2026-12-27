// FerryVNC is a native, multi-window VNC viewer.
package main

import (
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"os"
	"runtime"
	"strings"

	"github.com/LeeEirc/FerryVNC/internal/app"
	"github.com/LeeEirc/FerryVNC/internal/launch"
	"github.com/LeeEirc/FerryVNC/internal/ui/desktop"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func main() {
	args := os.Args[1:]
	if runtime.GOOS == "darwin" && len(args) > 0 && strings.HasPrefix(args[0], "-psn_") {
		args = args[1:]
	}
	req, err := startupRequest(args, os.LookupEnv)
	os.Unsetenv("FERRYVNC_PASSWORD")
	if errors.Is(err, flag.ErrHelp) {
		fmt.Print(launch.Usage)
		return
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "FerryVNC:", err)
		os.Exit(2)
	}

	// NSGo also scans argv for files and links, including host:port strings.
	// Consume arguments once. A CLI invocation owns its session and never
	// forwards credentials to a running instance.
	os.Args = os.Args[:1]
	opts := []nsgo.Option{
		nsgo.WindowSize(1120, 740), nsgo.LaunchFiles(nil),
		nsgo.WindowTitleBar(core.TitleBarHidden, desktop.CenterTitleHeight),
		nsgo.WindowMaterial(core.WindowMaterialPopover),
		nsgo.WindowConstraints(core.WindowConstraints{MinWidth: 660, MinHeight: 480}),
	}
	view := desktop.Root
	if len(args) > 0 {
		opts = append(opts, nsgo.InstanceKey(rand.Text()), nsgo.StartHidden())
		view = func(cx *core.Scope) core.Node {
			initial := req
			req = launch.Request{}
			return desktop.Direct(cx, initial)
		}
	} else if runtime.GOOS == "darwin" {
		// Launch Services delivers a cold-start URL via AppKit, not argv.
		opts = append(opts, nsgo.StartHidden())
	}
	nsgo.Run(func(cx *core.Scope) { nsgo.SetMainView(cx, view) }, opts...)
}

func startupRequest(args []string, lookup func(string) (string, bool)) (launch.Request, error) {
	// The Windows protocol registration quotes a single URL after "--".
	// Never interpret shell-supplied URL arguments as command-line flags.
	if len(args) == 2 && args[0] == "--" {
		return launch.ParseURL(args[1])
	}
	r, err := launch.Parse(args, lookup)
	if err != nil || r.Device == "" {
		return r, err
	}
	profiles, err := app.LoadProfiles()
	if err != nil {
		return launch.Request{}, fmt.Errorf("无法读取设备列表：%w", err)
	}
	r.Profile, err = r.Resolve(profiles)
	if err != nil {
		return launch.Request{}, err
	}
	r.Device = ""
	return r, nil
}
