package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

// wintunHash is that of bin/amd64/wintun.dll in wintun-0.14.1.zip.
const wintunHash = "e5da8447dc2c320edc0fc52fa01885c103de8c118481f683643cacc3220dafce"

const (
	serviceName = "RahHelper"
	helperPipe  = `\\.\pipe\rah-helper`
)

// pipeRights are reading and writing without the right to open another end under the same name, which would let any
// program pose as the helper.
const pipeRights = 0x12019b

func dialHelper() (net.Conn, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := winio.DialPipeAccessImpLevel(ctx, helperPipe, pipeRights, winio.PipeImpLevelIdentification) // else caller learns nothing
	if err == nil && !systemOwns(c) {
		c.Close()
		return nil, errNoHelper
	}
	return c, err
}

// systemOwns asks Windows whose pipe it is, as peerGate asks macOS who is calling. A config must reach the system's
// helper and nobody else, and pipeRights see to that only while it runs. What the system account makes belongs to the
// administrators, or to itself if it says so. A program without their rights can make nothing that belongs to either.
func systemOwns(c net.Conn) bool {
	sd, err := windows.GetSecurityInfo(windows.Handle(c.(interface{ Fd() uintptr }).Fd()), windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION)
	if err != nil {
		return false
	}
	owner, _, err := sd.Owner()
	return err == nil && (owner.IsWellKnown(windows.WinLocalSystemSid) || owner.IsWellKnown(windows.WinBuiltinAdministratorsSid))
}

var impersonateNamedPipeClient = windows.NewLazySystemDLL("advapi32.dll").NewProc("ImpersonateNamedPipeClient")

// caller asks Windows whose account is at the other end, as peerGate asks macOS. That cannot be made up, and it is the same
// again after a crash of the app. It is "" for a program that hides it, which the app does not.
func caller(c net.Conn) string {
	runtime.LockOSThread() // for a moment this thread is that account
	defer runtime.UnlockOSThread()
	if ok, _, _ := impersonateNamedPipeClient.Call(c.(interface{ Fd() uintptr }).Fd()); ok == 0 {
		return ""
	}
	user, err := windows.GetCurrentThreadToken().GetTokenUser()
	if back := windows.RevertToSelf(); back != nil {
		panic(back) // the helper must not go on as somebody else; Windows starts it again
	}
	if err != nil {
		return ""
	}
	return user.User.Sid.String()
}

func helperInstalled() bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Services\`+serviceName, registry.QUERY_VALUE)
	if err == nil {
		k.Close()
	}
	return err == nil
}

// RunHelper is the service's main loop. It runs as the system account and answers people signed in at this computer.
func RunHelper([]string) error {
	in, err := svc.IsWindowsService()
	if err != nil || !in {
		return errors.New("the helper is started by the system")
	}
	return svc.Run(serviceName, service{})
}

type service struct{}

func (service) Execute(_ []string, asks <-chan svc.ChangeRequest, state chan<- svc.Status) (bool, uint32) {
	state <- svc.Status{State: svc.StartPending}
	// SYSTEM and administrators in full; anyone signed in at the computer itself may talk to it, over the network nobody.
	l, err := winio.ListenPipe(helperPipe, &winio.PipeConfig{SecurityDescriptor: "D:P(D;;GA;;;NU)(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x12019b;;;IU)"})
	if err != nil {
		return false, 1
	}
	go serveHelper(l)
	state <- svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	for a := range asks {
		switch a.Cmd {
		case svc.Interrogate:
			state <- a.CurrentStatus
		case svc.Stop, svc.Shutdown:
			state <- svc.Status{State: svc.StopPending}
			l.Close()
			stopServing()
			return false, 0
		}
	}
	return false, 0
}

func elevated() bool { return windows.GetCurrentProcessToken().IsElevated() }

// InstallHelper registers the service. Without administrator rights it starts this program again with them, which makes
// Windows ask once.
func InstallHelper(...string) error {
	if !elevated() {
		if err := runElevated("install-helper"); err != nil {
			return err
		}
		return waitHelper()
	}
	exe, err := protectedCopy()
	if err != nil {
		return err
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	path := `"` + exe + `" helper`
	s, err := m.OpenService(serviceName)
	if err == nil {
		s.Control(svc.Stop)
		for range 50 {
			if st, err := s.Query(); err != nil || st.State == svc.Stopped {
				break
			}
			time.Sleep(100 * time.Millisecond)
		}
		c, err := s.Config()
		if err != nil {
			return err
		}
		c.BinaryPathName, c.StartType = path, mgr.StartAutomatic
		if err := s.UpdateConfig(c); err != nil {
			return err
		}
	} else {
		s, err = m.CreateService(serviceName, exe, mgr.Config{StartType: mgr.StartAutomatic, DisplayName: "Rah helper",
			Description: "Carries this computer's traffic for the Rah app while it is connected."}, "helper")
		if err != nil {
			return err
		}
		s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 2 * time.Second}}, 3600)
	}
	defer s.Close()
	if err := s.Start(); err != nil && !errors.Is(err, windows.ERROR_SERVICE_ALREADY_RUNNING) {
		return fmt.Errorf("starting the helper: %w", err)
	}
	return waitHelper()
}

// RemoveHelper stops and deletes the service.
func RemoveHelper() error {
	if !elevated() {
		return runElevated("remove-helper")
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(serviceName)
	if err != nil {
		return nil
	}
	defer s.Close()
	s.Control(svc.Stop)
	for range 50 {
		if st, err := s.Query(); err != nil || st.State == svc.Stopped {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	return s.Delete()
}

// protectedCopy returns the program's path when it already lies in Program Files (the installer put it there), or
// copies it there first: a service must not run from a folder that any program can write to.
func protectedCopy() (string, error) {
	self, err := os.Executable()
	if err != nil {
		return "", err
	}
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(strings.ToLower(self), strings.ToLower(root)+`\`) {
		return self, nil
	}
	dir := filepath.Join(root, "Rah")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	for _, f := range []string{filepath.Base(self), "wintun.dll"} {
		b, err := os.ReadFile(filepath.Join(filepath.Dir(self), f))
		if err != nil {
			return "", fmt.Errorf("%s is missing next to the app", f)
		}
		if f == "wintun.dll" && fmt.Sprintf("%x", sha256.Sum256(b)) != wintunHash {
			return "", errors.New("wintun.dll next to the app is not the right one")
		}
		to := filepath.Join(dir, map[bool]string{true: "Rah.exe", false: f}[f != "wintun.dll"])
		if err := os.WriteFile(to, b, 0o755); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, "Rah.exe"), nil
}

func runElevated(arg string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	verb, _ := windows.UTF16PtrFromString("runas")
	file, _ := windows.UTF16PtrFromString(self)
	args, _ := windows.UTF16PtrFromString(arg)
	if err := windows.ShellExecute(0, verb, file, args, nil, windows.SW_HIDE); err != nil {
		if errors.Is(err, windows.ERROR_CANCELLED) {
			return ErrDeclined
		}
		return err
	}
	return nil
}
