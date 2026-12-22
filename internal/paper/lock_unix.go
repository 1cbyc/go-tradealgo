//go:build unix

package paper

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

// Lock stops two programs from trading the same run. The system drops the lock
// when the program ends, even after a crash.
func Lock(path string) (release func() error, err error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path+".lock", os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		file.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, fmt.Errorf("%s is already being traded by another program", path)
		}
		return nil, err
	}
	return file.Close, nil
}
