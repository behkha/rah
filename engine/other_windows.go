package engine

import (
	"golang.org/x/sys/windows"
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
