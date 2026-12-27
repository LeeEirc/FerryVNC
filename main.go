// FerryVNC is a native, multi-window VNC viewer.
package main

import (
	"github.com/LeeEirc/FerryVNC/internal/ui/desktop"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func main() {
	nsgo.Run(func(cx *core.Scope) { nsgo.SetMainView(cx, desktop.Root) }, nsgo.WindowSize(1120, 740),
		nsgo.WindowTitleBar(core.TitleBarHidden, desktop.CenterTitleHeight),
		nsgo.WindowMaterial(core.WindowMaterialPopover),
		nsgo.WindowConstraints(core.WindowConstraints{MinWidth: 660, MinHeight: 480}))
}
