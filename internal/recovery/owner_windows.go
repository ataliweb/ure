//go:build windows

package recovery

// copyOwner does nothing: new files inherit their access list from the directory.
func copyOwner(path, like string) {}
