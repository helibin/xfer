//go:build !darwin && !linux && !windows

package app

import "errors"

func renameNoReplace(src, dst string) error {
	return errors.ErrUnsupported
}
