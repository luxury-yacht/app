// Package systemmemory reads how much memory the computer has.
package systemmemory

import "errors"

// Total returns the computer's installed memory in bytes.
func Total() (uint64, error) {
	bytes, err := total()
	if err == nil && bytes == 0 {
		err = errors.New("the system reported no memory")
	}
	return bytes, err
}
