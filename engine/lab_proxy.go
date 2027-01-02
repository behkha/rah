//go:build lab

package engine

import (
	"fmt"
	"strconv"
	"time"
)

// LabProxy offers every config of a list as a SOCKS proxy on this computer, the first on port, the next on the one after it. For
// measuring with other programs.
func LabProxy(text string, port int) {
	links, bad := ParseLinks(text)
	for _, b := range bad {
		fmt.Println("skipped:", b.Name, "-", b.Reason)
	}
	line, err := CurrentLine()
	if err != nil {
		fmt.Println(err)
		return
	}
	for i, l := range links {
		r := Route{Link: l}
		_, err := startCore(obj{"log": obj{"loglevel": "none"}, "policy": obj{"levels": obj{"0": obj{"bufferSize": 16 << 10}}},
			"inbounds":  []obj{{"listen": "127.0.0.1", "port": port + i, "protocol": "socks", "settings": obj{"udp": true}, "tag": "in" + strconv.Itoa(i)}},
			"outbounds": []obj{r.outbound("proxy", line.Iface)}}, map[string]*Route{"proxy": &r}, nil)
		fmt.Println(l.Kind(), "on 127.0.0.1:"+strconv.Itoa(port+i), line.Iface, err)
	}
	for range time.Tick(time.Second) {
		LabLookups()
	}
}

// LabLookups prints what every name server gave in the last second.
func LabLookups() {
	lookupWaysMu.Lock()
	defer lookupWaysMu.Unlock()
	for _, a := range lookupWays {
		a.mu.Lock()
		if time.Since(a.used) < 2*time.Second {
			s := time.Now().Format("15:04:05")
			for _, t := range a.talks {
				s += fmt.Sprintf(" | queue %d, under way %d of %d", len(t.first)+len(t.queue), t.out, int(t.want))
			}
			for _, w := range a.servers {
				alive := 0
				for _, p := range w.ports {
					if p.alive {
						alive++
					}
				}
				if alive > 0 {
					s += fmt.Sprintf(" | %s %dp %.0f/s %dms %.0f%% +%d -%d", w.addr, alive, w.rate, w.took.Milliseconds(), w.miss*100, w.heard, w.lost)
				}
			}
			fmt.Println(s)
		}
		a.mu.Unlock()
	}
}
