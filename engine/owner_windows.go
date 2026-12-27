package engine

import (
	"fmt"
	"path/filepath"
	"strings"
	"unsafe"

	xnet "github.com/xtls/xray-core/common/net"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// program finds the one that a flow comes from. Windows keeps a list by port, so where the flow goes does not matter.
func program(from, to xnet.Destination) (pid int, path string) {
	pid, _, path, err := xnet.FindProcess(to.Network.SystemString(), from.Address.IP().String(), uint16(from.Port), "", 0)
	if err != nil {
		return 0, ""
	}
	return pid, path
}

// processes calls f for every process until it says no.
func processes(f func(*windows.ProcessEntry32) bool) {
	all, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return
	}
	defer windows.CloseHandle(all)
	var p windows.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	for err = windows.Process32First(all, &p); err == nil && f(&p); err = windows.Process32Next(all, &p) {
	}
}

const webView = "msedgewebview2.exe"

// behind is the program that another one works for. Those that show pages with Windows' own engine leave the network to a
// process of that, which is a child of the first one it started.
func behind(pid int, path string) string {
	if !strings.HasSuffix(strings.ToLower(path), "/"+webView) {
		return ""
	}
	type process struct {
		parent uint32
		name   string
	}
	all := map[uint32]process{}
	processes(func(p *windows.ProcessEntry32) bool {
		all[p.ProcessID] = process{p.ParentProcessID, windows.UTF16ToString(p.ExeFile[:])}
		return true
	})
	p := all[uint32(pid)]
	for range 8 { // a number may have gone to a later process, and the way up lead round in a circle
		if !strings.EqualFold(p.name, webView) {
			return p.name
		}
		p = all[p.parent]
	}
	return ""
}

// programs are the ones this person has open, and those that told Windows where they are. Windows' own are not among them.
func programs() (out []Rule) {
	system, _ := windows.KnownFolderPath(windows.FOLDERID_Windows, 0)
	seen := map[string]bool{"": true, webView: true} // a browser has dozens of processes
	add := func(path string) {
		path = strings.Trim(path, `"`)
		name := strings.ToLower(filepath.Base(path))
		if !seen[name] && strings.HasSuffix(name, ".exe") && !strings.HasPrefix(strings.ToLower(path), strings.ToLower(system)+`\`) {
			seen[name] = true
			out = append(out, Rule{Name: filepath.Base(path), Title: described(path)})
		}
	}
	var here, there uint32
	windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &here)
	processes(func(p *windows.ProcessEntry32) bool {
		if windows.ProcessIdToSessionId(p.ProcessID, &there) == nil && there == here {
			if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, p.ProcessID); err == nil {
				path, size := make([]uint16, windows.MAX_LONG_PATH), uint32(windows.MAX_LONG_PATH)
				if windows.QueryFullProcessImageName(h, 0, &path[0], &size) == nil {
					add(windows.UTF16ToString(path[:size]))
				}
				windows.CloseHandle(h)
			}
		}
		return true
	})
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		list, err := registry.OpenKey(root, `SOFTWARE\Microsoft\Windows\CurrentVersion\App Paths`, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		names, _ := list.ReadSubKeyNames(-1)
		for _, name := range names {
			if k, err := registry.OpenKey(list, name, registry.QUERY_VALUE); err == nil {
				path, _, _ := k.GetStringValue("")
				if long, err := registry.ExpandString(path); err == nil {
					path = long
				}
				add(path)
				k.Close()
			}
		}
		list.Close()
	}
	return
}

// described is what a program calls itself, "Google Chrome" for chrome.exe, or "" when it says nothing.
func described(path string) string {
	n, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || n == 0 {
		return ""
	}
	info := make([]byte, n)
	if windows.GetFileVersionInfo(path, 0, n, unsafe.Pointer(&info[0])) != nil {
		return ""
	}
	var language *[2]uint16
	var text *uint16
	var size uint32
	if windows.VerQueryValue(unsafe.Pointer(&info[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&language), &size) != nil || size < 4 {
		return ""
	}
	where := fmt.Sprintf(`\StringFileInfo\%04x%04x\FileDescription`, language[0], language[1])
	if windows.VerQueryValue(unsafe.Pointer(&info[0]), where, unsafe.Pointer(&text), &size) != nil || size == 0 {
		return ""
	}
	return tidyTitle(windows.UTF16PtrToString(text))
}
