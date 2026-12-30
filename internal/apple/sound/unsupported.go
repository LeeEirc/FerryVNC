//go:build !darwin || ios || (!amd64 && !arm64)

package sound

func Available() bool             { return false }
func openOutput() (output, error) { return nil, ErrUnavailable }
