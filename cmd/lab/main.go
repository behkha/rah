//go:build lab

// lab runs a search from the command line. A development tool, not shipped.
package main

import (
	"fmt"
	"os"
	"strconv"

	"rah/engine"
)

func main() {
	if os.Getenv("LAB") == "worlds" {
		times, _ := strconv.Atoi(os.Getenv("TIMES"))
		engine.LabWorlds(os.Getenv("ONLY"), max(times, 1))
		return
	}
	text := ""
	for _, f := range os.Args[1:] {
		if f == "-saver" {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		text += string(b) + "\n"
	}
	if os.Getenv("LAB") == "names" {
		engine.LabNames(text)
		return
	}
	if os.Getenv("LAB") == "leak" {
		engine.LabLeak(text)
		return
	}
	if os.Getenv("LAB") == "hosts" {
		engine.LabHosts(text)
		return
	}
	if os.Getenv("LAB") == "proxy" {
		port, _ := strconv.Atoi(os.Getenv("PORT"))
		engine.LabProxy(text, port)
		return
	}
	if os.Getenv("LAB") == "open" {
		engine.LabOpen(text)
		return
	}
	if os.Getenv("LAB") == "pass" {
		engine.LabPass(text)
		return
	}
	engine.LabFind(text, os.Args[1] == "-saver")
}
