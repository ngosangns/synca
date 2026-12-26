//go:build !darwin

package updater

import "errors"

func swapPaths(_, _ string) error { return errors.ErrUnsupported }
