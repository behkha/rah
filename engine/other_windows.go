package engine

import (
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

// otherVPN names another tunnel that takes all traffic, if any.
func otherVPN() string {
	routes, err := winipcfg.GetIPForwardTable2(windows.AF_INET)
	if err != nil {
		return ""
	}
	for i := range routes {
		if routes[i].DestinationPrefix.PrefixLength > 1 {
			continue
		}
		row, err := routes[i].InterfaceLUID.Interface()
		if err == nil && row.OperStatus == winipcfg.IfOperStatusUp && isTunnel(row) && row.Alias() != tunName {
			return row.Alias()
		}
	}
	return ""
}

// languages are the ones the person has chosen, the first one first. Browsers tell every site, all of them or the first.
func languages() (out []string) {
	if k, err := registry.OpenKey(registry.CURRENT_USER, `Control Panel\International\User Profile`, registry.QUERY_VALUE); err == nil {
		defer k.Close()
		out, _, _ = k.GetStringsValue("Languages")
	}
	return
}
