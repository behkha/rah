package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// installer is the file on GitHub for this system.
const installer = "Rah.dmg"

var errByHand = errors.New("Rah could not take its own place here. Quit it, then drag the new one to Applications in the window that is open")

// runInstaller puts the version in the disk image where this one is. Where that does not work it opens the image, and the person does it
// as the first time.
func runInstaller(file, hash string) error {
	if err := check(file, hash); err != nil {
		return err
	}
	err := takePlace(file)
	if err == nil {
		return nil
	}
	note("update: it has to be done by hand: %v", err)
	if err := exec.Command("/usr/bin/open", file).Run(); err != nil {
		return err
	}
	return errByHand
}

// bundle is the folder of this app.
func bundle() (string, error) {
	self, err := os.Executable()
	if err == nil {
		self, err = filepath.EvalSymlinks(self) // the system lists programs by their real place, and follow looks there
	}
	if err != nil {
		return "", err
	}
	app, _, ok := strings.Cut(self, ".app/Contents/")
	if !ok {
		return "", errors.New("this is no app")
	}
	return app + ".app", nil
}

const besideOld = ".rah-before-"

// follow outlives this program. It waits for its end and opens the new version, which throws the old one away when it runs (tookPlace).
// Where that does not happen and nothing runs either, the old one gets its place back.
const follow = `while kill -0 "$1" 2>/dev/null; do sleep 0.2; done
/usr/bin/open "$2"
for i in $(seq 40); do sleep 1; [ -d "$3" ] || exit 0; done
ps -axo comm= | grep -Fxq "$2/Contents/MacOS/Rah" && exit 0
mv "$2" "$3/new.app" && mv "$3/Rah.app" "$2" && /usr/bin/open "$2"
rm -rf "$3"`

// takePlace exchanges this app for the one in a disk image, in one step: at no moment is there none.
func takePlace(image string) error {
	app, err := bundle()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	run := func(name string, args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
		if text := string(bytes.TrimSpace(out)); err != nil {
			return "", fmt.Errorf("%s: %w: %s", filepath.Base(name), err, text)
		} else {
			return text, nil
		}
	}
	// Beside the app, because only on one disk two things can change places in one step.
	beside, err := os.MkdirTemp(filepath.Dir(app), besideOld)
	if err != nil {
		return err
	}
	done := false
	defer func() {
		if !done {
			os.RemoveAll(beside)
		}
	}()
	next := filepath.Join(beside, "Rah.app")
	disk, err := os.MkdirTemp("", "rah-")
	if err != nil {
		return err
	}
	defer os.Remove(disk)
	if _, err := run("/usr/bin/hdiutil", "attach", "-quiet", "-nobrowse", "-readonly", "-mountpoint", disk, image); err != nil {
		return err
	}
	_, err = run("/usr/bin/ditto", filepath.Join(disk, "Rah.app"), next)
	if _, e := run("/usr/bin/hdiutil", "detach", "-quiet", "-force", disk); e != nil {
		note("update: the disk image stays open: %v", e)
	}
	if err != nil {
		return err
	}
	// It has to run on this Mac before it takes the place of one that does. Whoever has only this way past the filter could not fetch another.
	if _, err := run("/usr/bin/codesign", "--verify", "--deep", "--strict", next); err != nil {
		return err
	}
	needs, err := run("/usr/bin/plutil", "-extract", "LSMinimumSystemVersion", "raw", "-o", "-", filepath.Join(next, "Contents/Info.plist"))
	if err != nil {
		return err
	}
	if has, err := run("/usr/bin/sw_vers", "-productVersion"); err != nil || newer(needs, has) {
		return fmt.Errorf("it needs macOS %s, this is %s", needs, has)
	}
	if said, err := run(filepath.Join(next, "Contents/MacOS/Rah"), "operator", "2.144.0.1"); err != nil || said != "Irancell" {
		return fmt.Errorf("it does not run here: %v %s", err, said)
	}
	if err := unix.RenamexNp(next, app, unix.RENAME_SWAP); err != nil {
		return err
	}
	after := exec.Command("/bin/sh", "-c", follow, "sh", strconv.Itoa(os.Getpid()), app, beside)
	after.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := after.Start(); err != nil {
		unix.RenamexNp(next, app, unix.RENAME_SWAP)
		return err
	}
	done = true
	return nil
}

// tookPlace throws away the version before this one. That it is gone tells the shell that this one runs.
func tookPlace() {
	app, err := bundle()
	if err != nil {
		return
	}
	old, _ := filepath.Glob(filepath.Join(filepath.Dir(app), besideOld+"*"))
	for _, d := range old {
		if err := os.RemoveAll(d); err != nil {
			note("update: the version before is still there: %v", err)
		}
	}
}
