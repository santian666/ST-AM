//go:build windows

package updater

import (
	"os/exec"
	"syscall"
)

const createNoWindow = 0x08000000

func startHiddenPowerShell(psScript string) error {
	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", psScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		HideWindow:    true,
		CreationFlags: createNoWindow,
	}
	return cmd.Start()
}
