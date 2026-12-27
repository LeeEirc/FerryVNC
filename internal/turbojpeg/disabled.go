//go:build no_turbojpeg || (!amd64 && !arm64) || (!windows && !darwin && !linux) || android || ios

package turbojpeg

func load() *library { return nil }
