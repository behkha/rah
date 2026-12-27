package engine

/*
#include <dlfcn.h>
#include <libproc.h>

// The program the system holds responsible for another one. No header names this function. Should a macOS come without it, every
// program answers for itself.
static int responsible(int pid) {
	int (*ask)(int) = (int (*)(int))dlsym(RTLD_DEFAULT, "responsibility_get_pid_responsible_for_pid");
	return ask ? ask(pid) : pid;
}
*/
import "C"

import (
	"os"
	"path/filepath"
	"unsafe"
)

// behind is the path of the app that a program works for. Safari, and every app that shows pages with the system's own engine,
// leaves the network to a program of the system. What runs in a terminal works for that.
func behind(pid int, _ string) string {
	path := make([]byte, C.PROC_PIDPATHINFO_MAXSIZE)
	n := C.proc_pidpath(C.responsible(C.int(pid)), unsafe.Pointer(&path[0]), C.uint32_t(len(path)))
	return string(path[:max(0, int(n))])
}

// programs are the apps in the places for apps. Many makers put theirs into a folder there.
func programs() (out []Rule) {
	home, _ := os.UserHomeDir()
	for _, dir := range []string{"/Applications", filepath.Join(home, "Applications"), "/System/Applications",
		"/System/Cryptexes/App/System/Applications"} { // where Safari lies
		for _, deep := range []string{"*.app", "*/*.app"} {
			found, _ := filepath.Glob(filepath.Join(dir, deep))
			for _, path := range found {
				out = append(out, Rule{Name: filepath.Base(path)})
			}
		}
	}
	return
}
