//go:build !windows

package updater

func startHiddenPowerShell(_ string) error {
	return nil
}
