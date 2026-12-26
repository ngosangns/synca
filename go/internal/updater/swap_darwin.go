package updater

import "golang.org/x/sys/unix"

// swapPaths exchanges two paths in one step: at no moment is either missing.
func swapPaths(a, b string) error { return unix.RenamexNp(a, b, unix.RENAME_SWAP) }
