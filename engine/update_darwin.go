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

const thisOne = "this Mac"

var errByHand = errors.New("Rah could not take its own place here. Quit it, then drag the new one to Applications in the window that is open")

// errUnfit says why a version stays out. By hand it would not run here either.
type errUnfit string

func (e errUnfit) Error() string { return string(e) }

// runInstaller puts the version in the disk image where this one is. Where that does not work it opens the image, and the person does it
// as the first time.
func runInstaller(file string, r *Release) error {
	if err := check(file, r.Hash); err != nil {
		return err
	}
	err := takePlace(file, r.Version)
	if unfit := errUnfit(""); err == nil || errors.As(err, &unfit) {
		return err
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

const (
	besideOld = ".rah-before-" // a folder with the version before, beside the app
	goneOld   = ".rah-gone-"   // the same when nobody needs it any more
	runsFile  = "runs"         // in it, the process number of the new version
)

// follow outlives this program. It waits for its end and opens the new version, which leaves its process number with the old one (leftBehind)
// and throws that away once it has run for a while (proven). Where the new one ends before that, or never shows, the old one gets its place
// back and is opened again. It then finds the new one lying where it lay itself. Not by the program's place: ps writes letters that are not
// English in its own way.
const follow = `app=$2 old=$3 seen=
runs() { read -r p < "$old/` + runsFile + `" && kill -0 "$p"; }
while kill -0 "$1"; do sleep 0.2; done
/usr/bin/open "$app"
for i in $(seq 40); do
	sleep 1
	[ -d "$old" ] || exit 0
	if runs; then seen=1; elif [ "$seen" ] || [ $i -gt 25 ]; then break; fi
done
runs && exit 0
[ -d "$old" ] && mv "$app" "$old/new.app"
[ -e "$app" ] || { mv "$old/Rah.app" "$app" && /usr/bin/open "$app"; }`

// takePlace exchanges this app for the one in a disk image, in one step: at no moment is there none.
func takePlace(image, version string) error {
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
	next, mine := filepath.Join(beside, "Rah.app"), filepath.Join(beside, "Rah.dmg")
	// An image that is open already, after the way by hand, cannot be opened at another place. A copy of it can.
	if _, err := run("/bin/cp", "-c", image, mine); err != nil {
		return err
	}
	disk, err := os.MkdirTemp("", "rah-")
	if err != nil {
		return err
	}
	defer os.Remove(disk)
	if _, err := run("/usr/bin/hdiutil", "attach", "-quiet", "-nobrowse", "-readonly", "-mountpoint", disk, mine); err != nil {
		return err
	}
	_, err = run("/usr/bin/ditto", filepath.Join(disk, "Rah.app"), next)
	if _, e := run("/usr/bin/hdiutil", "detach", "-quiet", "-force", disk); e != nil {
		note("update: the disk image stays open: %v", e)
	}
	if err != nil {
		return err
	}
	os.Remove(mine)
	// It has to run on this Mac before it takes the place of one that does. Whoever has only this way past the filter could not fetch another.
	unfit := func(why error) error {
		note("update: %s does not run here: %v", version, why)
		return errUnfit("Rah " + version + " does not run on this Mac, so this one stays")
	}
	if _, err := run("/usr/bin/codesign", "--verify", "--deep", "--strict", next); err != nil {
		return unfit(err)
	}
	needs, err := run("/usr/bin/plutil", "-extract", "LSMinimumSystemVersion", "raw", "-o", "-", filepath.Join(next, "Contents/Info.plist"))
	if err != nil {
		return err
	}
	if has, err := run("/usr/bin/sw_vers", "-productVersion"); err == nil && newer(needs, has) {
		return errUnfit("Rah " + version + " needs macOS " + needs + ". This Mac has " + has)
	}
	if said, err := exec.CommandContext(ctx, filepath.Join(next, "Contents/MacOS/Rah"), "version").Output(); err != nil || string(bytes.TrimSpace(said)) != version {
		return unfit(fmt.Errorf("%v, it says %q", err, said))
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

// leftBehind finds where an update has put the version before this one, and says there that this one runs. back is a newer one that had to
// make way again, because it did not stay open.
func leftBehind(string) (folders []string, back string) {
	app, err := bundle()
	if err != nil {
		return
	}
	dir := filepath.Dir(app)
	list, _ := os.ReadDir(dir)
	for _, e := range list {
		d := filepath.Join(dir, e.Name())
		switch i, err := os.Lstat(d); {
		case err != nil || !i.IsDir() || int(i.Sys().(*syscall.Stat_t).Uid) != os.Getuid(): // or another person's, who updates at the moment
		case strings.HasPrefix(e.Name(), goneOld):
			os.RemoveAll(d)
		case strings.HasPrefix(e.Name(), besideOld):
			folders = append(folders, d)
			if v, err := exec.Command("/usr/bin/plutil", "-extract", "CFBundleShortVersionString", "raw", "-o", "-", filepath.Join(d, "new.app/Contents/Info.plist")).Output(); err == nil {
				back = string(bytes.TrimSpace(v))
			} else {
				os.WriteFile(filepath.Join(d, runsFile), []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600)
			}
		}
	}
	return
}

// setAside takes the folders from follow, each in one step. They can be deleted in any time after that.
func setAside(folders []string) (gone []string) {
	for _, d := range folders {
		to := filepath.Join(filepath.Dir(d), goneOld+strings.TrimPrefix(filepath.Base(d), besideOld))
		if err := os.Rename(d, to); err != nil {
			note("update: the other version is still there: %v", err)
			continue
		}
		gone = append(gone, to)
	}
	return
}
