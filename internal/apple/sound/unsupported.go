//go:build (!darwin && !windows && !linux) || ios || android || (!amd64 && !arm64)

package sound

func Available() bool             { return false }
func openOutput() (output, error) { return nil, ErrUnavailable }
