//go:build lab

package engine

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/net/proxy"
)

// LabNames asks the running connection's name service, the way programs do through the virtual card.
func LabNames(text string) {
	links, _ := ParseLinks(text)
	line, _ := CurrentLine()
	var l *Link
	for _, x := range links {
		if x.Network == "grpc" {
			l = x
		}
	}
	v, err := StartLive(Spec{Link: l.Raw, Front: true, Addr: knownEdges[0], Setup: Setup{Hello: HelloSplit}, Iface: line.Iface, Port: 21098, IranDirect: true, DNS: nameServers(context.Background(), os.Getenv("LABDNS"), line)})
	if err != nil {
		fmt.Println(err)
		return
	}
	defer v.Stop()
	fmt.Printf("DNS choice %q -> %+v\n", os.Getenv("LABDNS"), nameServers(context.Background(), os.Getenv("LABDNS"), line))
	u, _ := url.Parse("socks5://127.0.0.1:21098")
	d, _ := proxy.FromURL(u, nil)
	for _, name := range []string{"www.youtube.com", "x.com", "www.instagram.com", "github.com", "proof.ovh.net", "www.digikala.com", "www.mci.ir", "www.youtube.com"} {
		c, err := d.(proxy.ContextDialer).DialContext(context.Background(), "tcp", "9.9.9.9:53")
		if err != nil {
			fmt.Println(name, err)
			continue
		}
		c.SetDeadline(time.Now().Add(8 * time.Second))
		q := new(dns.Msg)
		q.SetQuestion(dns.Fqdn(name), dns.TypeA)
		t0 := time.Now()
		co := &dns.Conn{Conn: c}
		co.WriteMsg(q)
		a, err := co.ReadMsg()
		c.Close()
		if err != nil {
			fmt.Println(name, err)
			continue
		}
		out := ""
		for _, r := range a.Answer {
			if x, ok := r.(*dns.A); ok {
				out += " " + x.A.String()
			}
		}
		fmt.Printf("%-20s %4d ms %s\n", name, time.Since(t0).Milliseconds(), out)
	}
}
