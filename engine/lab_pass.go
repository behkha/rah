//go:build lab

package engine

import (
	"context"
	"fmt"
	"time"
)

// LabPass runs only the first part a few times, to see whether the same configs get through every time.
func LabPass(text string) {
	links, _ := ParseLinks(text)
	line, _ := CurrentLine()
	pw, _ := plainWay(line)
	configs := gather(links, serverNames(context.Background(), links, pw.Dial, nil), nil)
	for round := range 3 {
		t0 := time.Now()
		s := newSearch(line, pw.Dial, configs, Network{}, nil, false)
		ctx, end := s.start(context.Background())
		s.passStage(ctx)
		took := time.Since(t0).Seconds()
		pause(ctx, 9*time.Second) // the silent ones are still being tried
		end()
		fmt.Printf("round %d, %.1f s\n", round+1, took)
		for _, e := range s.entries {
			fmt.Printf("   %-18s", e.Name)
			for _, r := range e.passed {
				if !e.Front || r.addr == s.common() {
					fmt.Printf(" [%s %.2f %.2f]", r.setup.Words(), r.m.First, r.m.Open)
				}
			}
			fmt.Println()
		}
	}
}
