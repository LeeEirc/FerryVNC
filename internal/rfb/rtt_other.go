//go:build !darwin && !linux && !windows

package rfb

import "time"

func socketRTT(uintptr) time.Duration { return 0 }
