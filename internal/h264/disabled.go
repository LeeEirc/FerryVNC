//go:build no_h264 || (!amd64 && !arm64) || (!windows && !darwin && !linux) || android || ios

package h264

func load() codecs { return codecs{} }
