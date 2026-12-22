//go:build !unix

package paper

// Lock does nothing on systems without flock.
func Lock(string) (release func() error, err error) {
	return func() error { return nil }, nil
}
