//go:build lab

package engine

import (
	"context"
	"fmt"
	"time"
)

// LabPass runs only the first stage a few times, to see whether the same configs get through every time.
func LabPass(text string) {
	links, _ := ParseLinks(text)
	line, _ := CurrentLine()
	pw, _ := plainWay(line)
	configs := gather(links, serverNames(context.Background(), links, pw.Dial), nil)
	for round := range 3 {
		t0 := time.Now()
		s := newSearch(line, pw.Dial, configs, Network{}, false)
		s.passStage(context.Background())
		fmt.Printf("round %d, %.1f s\n", round+1, time.Since(t0).Seconds())
		for _, e := range s.entries {
			fmt.Printf("   %-18s", e.Name)
			for _, p := range e.passed {
				fmt.Printf(" [%s %.2f]", p.setup.Words(), p.m.First)
			}
			fmt.Println()
		}
	}
}
