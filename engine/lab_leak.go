//go:build lab

package engine

import (
	"context"
	"fmt"
	"os"
	"time"
)

// LabLeak says where the first config that works comes out and who hears the names, asked in four ways: as this computer's programs do it
// now, as browsers do through the proxy, past the tunnel at the name server in LABDNS (the router when it is empty), which has to be a
// leak in Iran, and with somebody who never answers.
func LabLeak(text string) {
	ctx := context.Background()
	line, err := CurrentLine()
	if err != nil {
		fmt.Println(err)
		return
	}
	id, _ := line.Look(ctx, nil)
	fmt.Printf("the line is %s's, country %s\n", id.Name, id.Country)
	links, _ := ParseLinks(text)
	pw, err := plainWay(line)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer pw.Close()
	const port = 21097
	for _, c := range gather(links, serverNames(ctx, links, pw.Dial, nil), nil) {
		if len(c.Addrs) == 0 {
			continue
		}
		for _, p := range guesses(c, nil) {
			s := Spec{Link: c.Link.Raw, Front: c.Front, Addr: p.Addr, Setup: p.Setup, Iface: line.Iface, Port: port}
			v, err := StartLive(s)
			if err != nil {
				continue
			}
			out := comesOut(ctx, portDial(port))
			if out == nil {
				v.Stop()
				continue
			}
			fmt.Printf("%s comes out in %s\n", c.Name, out.Country)
			whole := s
			whole.Whole = true
			at := first(os.Getenv("LABDNS"), line.Gateway)
			for _, w := range []struct {
				how string
				s   Spec
				ask nameAsker
			}{
				{"as programs do now", whole, systemNames},
				{"as browsers do", s, systemNames},
				{"past the tunnel", whole, func(ctx context.Context, name string) ([]string, error) {
					addrs, _, err := askDirect(ctx, line, at, name)
					return addrs, err
				}},
				{"nobody answers", whole, func(ctx context.Context, name string) ([]string, error) { return nil, errNoLine }},
			} {
				t0 := time.Now()
				l := w.s.leak(ctx, id, out, w.ask)
				fmt.Printf("%-20s %-8s %v  %.1f s\n", w.how, l.State, l.By, time.Since(t0).Seconds())
			}
			fmt.Printf("%-20s %v\n", "the system asks Rah", asksRah())
			own := whole
			own.DNS = []NameServer{{Addr: "192.0.2.53", Direct: true}}
			fmt.Printf("%-20s %-8s\n", "own server", own.leak(ctx, id, out, systemNames).State)
			for _, w := range []struct {
				name string
				ask  leakService
			}{{"bash.ws", bashWS}, {"ip-api.com", ipAPI}} {
				t0 := time.Now()
				seen, err := w.ask(ctx, systemNames, portDial(port))
				names := map[string]int{}
				for _, x := range seen {
					names[x.name()]++
				}
				fmt.Printf("%-20s %v %v  %.1f s\n", w.name, names, err, time.Since(t0).Seconds())
			}
			v.Stop()
			return
		}
	}
	fmt.Println("no config gets through")
}
