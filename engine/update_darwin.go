package engine

import "os/exec"

// installer is the file on GitHub for this system.
const installer = "Rah.dmg"

// runInstaller opens the disk image. The person drags the app out of it, as the first time.
func runInstaller(file, hash string) error {
	if err := check(file, hash); err != nil {
		return err
	}
	return exec.Command("/usr/bin/open", file).Run()
}
