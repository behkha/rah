package engine

import (
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

var proxyKinds = []string{"webproxy", "securewebproxy", "socksfirewallproxy"}

func networksetup(args ...string) (string, error) {
	out, err := exec.Command("/usr/sbin/networksetup", args...).CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("networksetup: %s", strings.TrimSpace(string(out)))
	}
	return string(out), nil
}

func services() []string {
	out, err := networksetup("-listallnetworkservices")
	if err != nil {
		return nil
	}
	var list []string
	for i, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if i > 0 && l != "" && !strings.HasPrefix(l, "*") {
			list = append(list, l)
		}
	}
	return list
}

type proxySetting struct{ service, kind, host, port string }

func readProxy(service, kind string) (on bool, p proxySetting) {
	out, _ := networksetup("-get"+kind, service)
	p = proxySetting{service: service, kind: kind}
	for _, l := range strings.Split(out, "\n") {
		k, v, _ := strings.Cut(l, ":")
		switch v = strings.TrimSpace(v); k {
		case "Enabled":
			on = v == "Yes"
		case "Server":
			p.host = v
		case "Port":
			p.port = v
		}
	}
	return
}

// useSystemProxy sends the programs that follow the system's proxy setting to the local port, and returns how to put
// back what was set before.
func useSystemProxy(port int) (undo func(), err error) {
	var before []proxySetting
	list := services()
	undo = func() {
		clearSystemProxy(port)
		for _, p := range before {
			networksetup("-set"+p.kind, p.service, p.host, p.port)
		}
	}
	for _, s := range list {
		for _, k := range proxyKinds {
			if on, p := readProxy(s, k); on && !(p.host == "127.0.0.1" && p.port == strconv.Itoa(port)) {
				before = append(before, p)
			}
			if _, err := networksetup("-set"+k, s, "127.0.0.1", strconv.Itoa(port)); err != nil {
				undo()
				return nil, err
			}
		}
	}
	return undo, nil
}

// clearSystemProxy switches the setting off where it points at our port: after disconnecting, or at the start after a crash.
func clearSystemProxy(port int) {
	for _, s := range services() {
		for _, k := range proxyKinds {
			if on, p := readProxy(s, k); on && p.host == "127.0.0.1" && p.port == strconv.Itoa(port) {
				networksetup("-set"+k+"state", s, "off")
			}
		}
	}
}
