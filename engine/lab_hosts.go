//go:build lab

package engine

import (
	"context"
	"fmt"
	"io"
	"time"
)

// LabHosts asks each test host for a megabyte through one config, and one that refuses for the turn-taking.
func LabHosts(text string) {
	links, _ := ParseLinks(text)
	line, err := CurrentLine()
	if err != nil {
		fmt.Println(err)
		return
	}
	var r Route
	for _, l := range links {
		if l.Network == "grpc" {
			r = Route{Link: l, Front: true, Addr: knownEdges[0], Setup: Setup{Hello: HelloSplit}}
		}
	}
	t, err := OpenTunnel(r, line.Iface)
	if err != nil {
		fmt.Println(err)
		return
	}
	defer t.Close()
	ctx := context.Background()
	c := browser(t.Dial, true, 0)
	try := func(name string, get func() io.ReadCloser) {
		t0 := time.Now()
		body := get()
		if body == nil {
			fmt.Printf("%-100s no answer after %.1f s\n", name, time.Since(t0).Seconds())
			return
		}
		first := time.Since(t0)
		n, err := io.Copy(io.Discard, body)
		body.Close()
		fmt.Printf("%-100s first byte %.2f s, %d bytes in %.2f s, %v\n", name, first.Seconds(), n, time.Since(t0).Seconds(), err)
	}
	for _, s := range sources {
		try(s.url, func() io.ReadCloser { return s.ask(ctx, c, 8*megabyte, megabyte) })
	}
	refusing := &source{url: "https://hel1-speed.hetzner.com/no-such-file"}
	sources = append([]*source{refusing}, sources...)
	for i := range 2 * len(sources) {
		try(fmt.Sprintf("turn %d", i+1), func() io.ReadCloser { return fetch(ctx, c, i, 0, megabyte/10) })
	}
	fmt.Println("the refusing host rests for", refusing.bad.Load()-time.Now().Unix(), "s; the others:")
	for _, s := range sources[1:] {
		fmt.Println("  ", s.bad.Load(), s.url)
	}
}
