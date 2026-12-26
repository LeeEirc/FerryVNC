// FerryVNC is a native, single-session VNC viewer.
package main

import (
	"github.com/LeeEirc/FerryVNC/internal/ui/desktop"
	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
)

func main() {
	nsgo.Run(desktop.Root, nsgo.WindowSize(1120, 740),
		nsgo.WindowMaterial(core.WindowMaterialPopover),
		nsgo.WindowConstraints(core.WindowConstraints{MinWidth: 850, MinHeight: 560}))
}
