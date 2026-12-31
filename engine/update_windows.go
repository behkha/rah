package engine

import (
	"errors"
	"os"

	"golang.org/x/sys/windows"
)

// installer is the file on GitHub for this system.
const installer = "Rah-Setup.exe"

// runInstaller starts the installer, for which Windows asks once. It ends this app itself, exchanges it and opens it again. Told that it is
// an update it waits for no click.
func runInstaller(file string, r *Release) error {
	name, err := windows.UTF16PtrFromString(file)
	if err != nil {
		return err
	}
	// Open like this nobody can write to the file or put another in its place between the check and the start. It would get the
	// rights the person gives to the installer.
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), file)
	defer f.Close()
	if err := checkOpen(f, r.Hash); err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	args, _ := windows.UTF16PtrFromString("/UPDATE")
	if err := windows.ShellExecute(0, verb, name, args, nil, windows.SW_SHOWNORMAL); errors.Is(err, windows.ERROR_CANCELLED) {
		return ErrDeclined
	} else if err != nil {
		return err
	}
	return nil
}

// leftBehind has nothing to find here: the installer tries the new version before the old one makes way, and leaves nothing of it.
func leftBehind() (folders []string, back string) { return }
