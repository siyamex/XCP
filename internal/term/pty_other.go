//go:build !linux

package term

import "errors"

// LoginShell needs Linux.
func LoginShell(string) Spawner {
	return func(int, int) (Process, error) { return nil, errors.New("terminals need Linux") }
}
