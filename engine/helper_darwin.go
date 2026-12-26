package engine

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const (
	helperLabel = "app.rah.helper"
	helperPath  = "/Library/PrivilegedHelperTools/" + helperLabel
	helperPlist = "/Library/LaunchDaemons/" + helperLabel + ".plist"
	helperSock  = "/var/run/rah.sock"
)

func dialHelper() (net.Conn, error) { return net.DialTimeout("unix", helperSock, 2*time.Second) }

func helperInstalled() bool { _, err := os.Stat(helperPlist); return err == nil }

// RunHelper is the helper's main loop. It runs as root and serves only the person it was installed for.
func RunHelper(args []string) error {
	if os.Geteuid() != 0 || len(args) != 1 {
		return errors.New("the helper is started by the system")
	}
	uid, err := strconv.ParseUint(args[0], 10, 32)
	if err != nil {
		return err
	}
	os.Remove(helperSock)
	l, err := net.Listen("unix", helperSock)
	if err != nil {
		return err
	}
	if err := os.Chown(helperSock, int(uid), 0); err != nil {
		return err
	}
	if err := os.Chmod(helperSock, 0o600); err != nil {
		return err
	}
	end := make(chan os.Signal, 1)
	signal.Notify(end, unix.SIGTERM, unix.SIGINT)
	go func() { <-end; stopServing(); os.Exit(0) }()
	journal.person = caller(nil) // nobody else can ask, so no line has to wait for whoever starts a tunnel
	return serveHelper(peerGate{l, uint32(uid)})
}

// peerGate drops connections of anyone but the owner. The file's rights already say so; this asks the system who is calling.
type peerGate struct {
	net.Listener
	uid uint32
}

func (g peerGate) Accept() (net.Conn, error) {
	for {
		c, err := g.Listener.Accept()
		if err != nil {
			return nil, err
		}
		ok := false
		if raw, err := c.(*net.UnixConn).SyscallConn(); err == nil {
			raw.Control(func(fd uintptr) {
				cred, err := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
				ok = err == nil && cred.Uid == g.uid
			})
		}
		if ok {
			return c, nil
		}
		c.Close()
	}
}

// caller says who is at the other end. Here that is always the owner: peerGate lets nobody else through.
func caller(net.Conn) string { return "owner" }

// InstallHelper copies this program to a place only the system can change and starts it from there. macOS asks for the
// password once. Run with the rights already (an installer), it takes the person's user number as its argument.
func InstallHelper(args ...string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	uid := strconv.Itoa(os.Getuid())
	if os.Geteuid() == 0 {
		if len(args) != 1 {
			return errors.New("whose helper? give the user number")
		}
		if _, err := strconv.ParseUint(args[0], 10, 32); err != nil {
			return err
		}
		uid = args[0]
	}
	plist := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>` + helperLabel + `</string>
<key>ProgramArguments</key><array><string>` + helperPath + `</string><string>helper</string><string>` + uid + `</string></array>
<key>RunAtLoad</key><true/><key>KeepAlive</key><true/><key>ProcessType</key><string>Interactive</string>
</dict></plist>`
	own, err := os.ReadFile(self)
	if err != nil {
		return err
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(own))
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	script := strings.Join([]string{
		"set -e",
		"mkdir -p /Library/PrivilegedHelperTools",
		"launchctl bootout system/" + helperLabel + " 2>/dev/null || true",
		// cat, not cp: a copy keeps the mark of a downloaded file, and the system may hold back a helper that carries it
		"cat " + q(self) + " > " + q(helperPath+".new"),
		"chown root:wheel " + q(helperPath+".new"),
		// the file could have been exchanged while the question was on screen
		"[ \"$(/usr/bin/shasum -a 256 " + q(helperPath+".new") + " | cut -d' ' -f1)\" = " + hash + " ] || { rm -f " + q(helperPath+".new") + "; exit 1; }",
		"chmod 755 " + q(helperPath+".new"),
		"mv -f " + q(helperPath+".new") + " " + q(helperPath),
		"echo " + base64.StdEncoding.EncodeToString([]byte(plist)) + " | base64 -D > " + q(helperPlist),
		"chown root:wheel " + q(helperPlist),
		"chmod 644 " + q(helperPlist),
		"launchctl bootstrap system " + q(helperPlist),
	}, "\n")
	if os.Geteuid() == 0 {
		if out, err := exec.Command("/bin/sh", "-c", script).CombinedOutput(); err != nil {
			return fmt.Errorf("installing the helper: %s", strings.TrimSpace(string(out)))
		}
		return nil
	}
	if err := asRoot(script, "Rah needs your permission once, to carry the whole computer’s traffic."); err != nil {
		return err
	}
	return waitHelper()
}

// RemoveHelper takes the helper off the computer.
func RemoveHelper() error {
	return asRoot("launchctl bootout system/"+helperLabel+" 2>/dev/null || true\nrm -f '"+helperPath+"' '"+helperPath+".crash' '"+helperPlist+"' '"+helperSock+"'",
		"Rah needs your permission to remove its helper.")
}

func asRoot(script, why string) error {
	lit := func(s string) string {
		return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`).Replace(s) + `"`
	}
	out, err := exec.Command("/usr/bin/osascript", "-e",
		"do shell script "+lit(script)+" with prompt "+lit(why)+" with administrator privileges").CombinedOutput()
	if err != nil {
		if strings.Contains(string(out), "-128") {
			return ErrDeclined
		}
		return fmt.Errorf("installing the helper: %s", strings.TrimSpace(string(out)))
	}
	return nil
}
