//go:build linux

package systemmemory

import "golang.org/x/sys/unix"

func total() (uint64, error) {
	var info unix.Sysinfo_t
	if err := unix.Sysinfo(&info); err != nil {
		return 0, err
	}
	// Totalram is 32 bits wide on some architectures, and counts units of this size.
	return uint64(info.Totalram) * uint64(info.Unit), nil
}
