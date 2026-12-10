//go:build windows

package install

// availableDiskBytes is not probed on Windows: restore is unsupported there,
// and snapshot publication keeps its previous admission behavior.
func availableDiskBytes(string) (int64, error) { return 1 << 62, nil }
