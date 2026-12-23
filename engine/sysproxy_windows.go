package engine

import (
	"strconv"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const inetSettings = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

var internetSetOption = windows.NewLazySystemDLL("wininet.dll").NewProc("InternetSetOptionW")

func tellPrograms() {
	internetSetOption.Call(0, 39, 0, 0) // INTERNET_OPTION_SETTINGS_CHANGED
	internetSetOption.Call(0, 37, 0, 0) // INTERNET_OPTION_REFRESH
}

// useSystemProxy sends the programs that follow the system's proxy setting to the local port, and returns how to put
// back what was set before.
func useSystemProxy(port int) (undo func(), err error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, inetSettings, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	ours := "127.0.0.1:" + strconv.Itoa(port)
	on, _, _ := k.GetIntegerValue("ProxyEnable")
	server, _, _ := k.GetStringValue("ProxyServer")
	bypass, _, _ := k.GetStringValue("ProxyOverride")
	if err := k.SetStringValue("ProxyServer", ours); err != nil {
		return nil, err
	}
	k.SetStringValue("ProxyOverride", "localhost;127.*;10.*;172.16.*;192.168.*;<local>")
	if err := k.SetDWordValue("ProxyEnable", 1); err != nil {
		return nil, err
	}
	tellPrograms()
	return func() {
		clearSystemProxy(port)
		if server != "" && server != ours {
			if k, err := registry.OpenKey(registry.CURRENT_USER, inetSettings, registry.SET_VALUE); err == nil {
				k.SetStringValue("ProxyServer", server)
				k.SetStringValue("ProxyOverride", bypass)
				k.SetDWordValue("ProxyEnable", uint32(on))
				k.Close()
				tellPrograms()
			}
		}
	}, nil
}

// clearSystemProxy switches the setting off where it points at our port: after disconnecting, or at the start after a crash.
func clearSystemProxy(port int) {
	k, err := registry.OpenKey(registry.CURRENT_USER, inetSettings, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	if s, _, _ := k.GetStringValue("ProxyServer"); s == "127.0.0.1:"+strconv.Itoa(port) {
		k.SetDWordValue("ProxyEnable", 0)
		k.DeleteValue("ProxyServer")
		tellPrograms()
	}
}
