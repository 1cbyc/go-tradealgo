//go:build !unix && !windows

package paper

import "errors"

// Lock refuses, as nothing would stop two programs from trading the same run.
func Lock(string) (release func() error, err error) {
	return nil, errors.New("paper trading is not supported on this system")
}
