package engine

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// installer is the file on GitHub for this system.
const installer = "Rah-Setup.exe"

const thisOne = "this computer"

// started is the installer that runs. It opens itself once more by its name, so nobody may change it before this program ends.
var started *os.File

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
	if err = checkOpen(f, r.Hash); err == nil {
		verb, _ := windows.UTF16PtrFromString("runas")
		args, _ := windows.UTF16PtrFromString("/UPDATE")
		if err = windows.ShellExecute(0, verb, name, args, nil, windows.SW_SHOWNORMAL); err == nil {
			started = f
			return nil
		}
		if errors.Is(err, windows.ERROR_CANCELLED) {
			err = ErrDeclined
		}
	}
	f.Close()
	return err
}

// mark is a file through which the installer and the version it has put in place know of each other. See .onInstSuccess in build/rah.nsi.
const mark = "updating"

// leftBehind answers the installer that this version runs, by its process number. Or it learns that this one is back, because the version
// named there did not stay open.
func leftBehind(data string) (marks []string, back string) {
	file := filepath.Join(data, mark)
	b, err := os.ReadFile(file)
	if err != nil {
		return
	}
	back, _ = strings.CutPrefix(string(b), "back ")
	if back == string(b) {
		back = ""
		os.WriteFile(file, []byte(strconv.Itoa(os.Getpid())), 0o600)
	}
	return []string{file}, back
}

// setAside takes the mark away, and the installer throws the version before away. It reads the mark once a second and has it open then.
func setAside(marks []string) []string {
	for _, m := range marks {
		for n := 0; n < 20 && os.Remove(m) != nil; n++ {
			time.Sleep(50 * time.Millisecond)
		}
	}
	return nil
}
