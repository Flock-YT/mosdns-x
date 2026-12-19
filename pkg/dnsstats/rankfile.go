//go:build !windows

package dnsstats

import "os"

// Unlink the private file before writing any names. Closing the descriptor,
// including on process exit, releases its storage.
func openRankFile(dir string) (*os.File, error) {
	f, err := os.CreateTemp(dir, ".domains-*")
	if err != nil {
		return nil, err
	}
	if err := os.Remove(f.Name()); err != nil {
		_ = f.Close()
		return nil, err
	}
	return f, nil
}
