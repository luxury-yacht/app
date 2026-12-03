//go:build !darwin && !linux && !windows

package filetransfer

import "errors"

// renameNoReplace has no single-step form here; moveInto takes the name first.
func renameNoReplace(_, _ string) error {
	return errors.ErrUnsupported
}
