//go:build lab

// farend is a throwaway server for trying the app on a machine without real configs. It listens on this computer's own
// address, writes links for itself to a file and logs what passes through it.
package main

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/infra/conf/serial"
	_ "github.com/xtls/xray-core/main/distro/all"

	"rah/engine"
)

type obj = map[string]any

func main() {
	dir, up := os.Args[1], 0
	if len(os.Args) > 2 { // a second one beside the first: this much higher ports
		up, _ = strconv.Atoi(os.Args[2])
	}
	line, err := engine.CurrentLine()
	if err != nil {
		panic(err)
	}
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	id := fmt.Sprintf("%x-%x-%x-%x-%x", b[:4], b[4:6], b[6:8], b[8:10], b[10:])
	clients := obj{"clients": []obj{{"id": id}}, "decryption": "none"}
	in := func(port int, stream obj) obj {
		return obj{"listen": line.IP, "port": port, "protocol": "vless", "settings": clients, "streamSettings": stream, "tag": fmt.Sprint("in-", port)}
	}
	cfg := obj{
		"log": obj{"access": filepath.Join(dir, "farend.log"), "loglevel": "warning"},
		"inbounds": []obj{
			in(18443+up, obj{"network": "raw"}),
			in(18080+up, obj{"network": "ws", "wsSettings": obj{"path": "/try"}}),
			in(18090+up, obj{"network": "xhttp", "xhttpSettings": obj{"path": "/x", "mode": "auto"}}),
		},
		// Bound to the real network card, or its own traffic would enter the tunnel it is the far end of. The core lets nobody reach addresses in
		// the house through a server; this computer's own is where the pretend GitHub of an update is (build/test/github.mjs).
		"outbounds": []obj{{"protocol": "freedom", "settings": obj{"domainStrategy": "UseIPv4", "firewall": []obj{{"action": "allow", "ip": []string{line.IP}}}}, "streamSettings": obj{"sockopt": obj{"interface": line.Iface}}}},
		"dns":       obj{"servers": []any{"https+local://1.1.1.1/dns-query"}},
	}
	data, _ := json.Marshal(cfg)
	pb, err := serial.LoadJSONConfig(bytes.NewReader(data))
	if err != nil {
		panic(err)
	}
	inst, err := core.New(pb)
	if err != nil {
		panic(err)
	}
	if err := inst.Start(); err != nil {
		panic(err)
	}
	links := fmt.Sprintf("vless://%s@%s:%d?type=tcp&security=none#try tcp\nvless://%s@%s:%d?type=ws&path=%%2Ftry&security=none#try ws\nvless://%s@%s:%d?type=xhttp&path=%%2Fx&security=none#try xhttp\nvless://%s@%s:%d?type=tcp&security=none#try dead\n",
		id, line.IP, 18443+up, id, line.IP, 18080+up, id, line.IP, 18090+up, id, line.IP, 18999+up)
	if err := os.WriteFile(filepath.Join(dir, "configs.txt"), []byte(links), 0o600); err != nil {
		panic(err)
	}
	fmt.Println("far end ready on", line.IP, "card", line.Iface)
	select {}
}
