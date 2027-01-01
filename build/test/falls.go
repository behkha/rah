//go:build ignore

// A new version of Rah for Windows that falls over: it tells its number and answers the installer as Rah does, and ends three seconds later.
// For the check that the version before gets its place back (drive.mjs).
package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func main() {
	if len(os.Args) > 1 {
		if os.Args[1] == "version" {
			fmt.Println("99.0.0")
		}
		return
	}
	data, _ := os.UserConfigDir()
	os.WriteFile(filepath.Join(data, "Rah", "updating"), []byte(strconv.Itoa(os.Getpid())), 0o600)
	time.Sleep(3 * time.Second)
	os.Exit(1)
}
