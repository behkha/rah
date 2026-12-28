package engine

/*
#include <arpa/inet.h>
#include <dlfcn.h>
#include <libproc.h>
#include <stdlib.h>
#include <string.h>

// The program the system holds responsible for another one. No header names this function. Should a macOS come without it, every
// program answers for itself.
static int responsible(int pid) {
	int (*ask)(int) = (int (*)(int))dlsym(RTLD_DEFAULT, "responsibility_get_pid_responsible_for_pid");
	return ask ? ask(pid) : pid;
}

struct flow {
	int tcp, v4;
	unsigned char near[16], far[16]; // of an IPv4 address only the last four bytes count
	int near_port, far_port;         // no far_port: where it goes is not known
};

// Whether the address of a socket is the one in the packet. Inside a link-local IPv6 address, fe80::, macOS keeps the number of its card,
// and the packet does not have it. The virtual card has only such an address for IPv6.
static int same(const void *socket, const void *packet, const struct flow *f) {
	const unsigned char *s = socket, *p = packet;
	if (f->v4) return !memcmp(s + 12, p + 12, 4);
	int local = p[0] == 0xfe && (p[1] & 0xc0) == 0x80;
	return !memcmp(s, p, local ? 2 : 4) && !memcmp(s + 4, p + 4, 12);
}

// Whether a program has the socket that a flow comes from.
static int has(int pid, const struct flow *f, struct proc_fdinfo **files, int *room) {
	static const char any[16];
	int n;
	while ((n = proc_pidinfo(pid, PROC_PIDLISTFDS, 0, *files, *room * sizeof **files)) == *room * (int)sizeof **files) {
		struct proc_fdinfo *more = realloc(*files, 2 * *room * sizeof **files); // it was full: there may be others
		if (!more) break;
		*files = more;
		*room *= 2;
	}
	for (int i = 0; i < n / (int)sizeof **files; i++) {
		struct socket_fdinfo s;
		if ((*files)[i].proc_fdtype != PROX_FDTYPE_SOCKET ||
			proc_pidfdinfo(pid, (*files)[i].proc_fd, PROC_PIDFDSOCKETINFO, &s, sizeof s) != (int)sizeof s ||
			s.psi.soi_kind != (f->tcp ? SOCKINFO_TCP : SOCKINFO_IN) || s.psi.soi_protocol != (f->tcp ? IPPROTO_TCP : IPPROTO_UDP))
			continue;
		const struct in_sockinfo *in = &s.psi.soi_proto.pri_in; // what is there for TCP begins with the same
		if (!(in->insi_vflag & (f->v4 ? INI_IPV4 : INI_IPV6)) || (unsigned short)in->insi_lport != htons(f->near_port)) continue;
		if (!same(&in->insi_laddr, f->near, f) && !same(&in->insi_laddr, any, f)) continue;
		if (!in->insi_fport) { // UDP that sends wherever it likes, or TCP that only waits for others
			if (f->tcp) continue;
		} else if (f->far_port) {
			if ((unsigned short)in->insi_fport != htons(f->far_port) || !same(&in->insi_faddr, f->far, f)) continue;
		}
		return 1;
	}
	return 0;
}

// The program that a flow comes from, 0 when there is none. Those in first are asked before all others.
static int find(const struct flow *f, const int *first, int firsts) {
	int found = 0, room = 1024, n = 0, *all = NULL;
	struct proc_fdinfo *files = malloc(room * sizeof *files);
	for (int i = 0; files && !found && i < firsts; i++)
		if (has(first[i], f, &files, &room)) found = first[i];
	if (files && !found && (n = proc_listallpids(NULL, 0)) > 0 && (all = malloc((n + 100) * sizeof *all)))
		n = proc_listallpids(all, (n + 100) * sizeof *all);
	for (int i = 0; all && !found && i < n; i++) {
		int asked = 0;
		for (int k = 0; k < firsts; k++) asked |= first[k] == all[i];
		if (!asked && has(all[i], f, &files, &room)) found = all[i];
	}
	free(all);
	free(files);
	return found;
}
*/
import "C"

import (
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"unsafe"

	xnet "github.com/xtls/xray-core/common/net"
)

// lately are the programs that were found last, the newest first. Most flows are from one of them, and asking all the others
// takes some milliseconds. Only a few look at a time: when a browser opens a hundred connections at once, the first ones find it
// for the rest.
var (
	lately struct {
		sync.Mutex
		pids []C.int
	}
	looks = make(chan struct{}, 4)
)

// program finds the one that a flow comes from. The core can do that too. But on the Mac it takes a port also for the one with the
// two bytes the other way round, and when it does not find the program it is content with one that has only the port in common.
func program(from, to xnet.Destination) (pid int, path string) {
	if own, err := xnet.IsLocal(from.Address.IP()); err != nil || !own {
		return 0, "" // another computer's, which goes online through this one
	}
	near, _ := netip.AddrFromSlice(from.Address.IP())
	f := C.struct_flow{near: bytes16(near), near_port: C.int(from.Port)}
	if near.Unmap().Is4() {
		f.v4 = 1
	}
	if to.Network == xnet.Network_TCP {
		f.tcp = 1
	}
	if to.Address != nil {
		far, _ := netip.AddrFromSlice(to.Address.IP())
		f.far, f.far_port = bytes16(far), C.int(to.Port)
	}
	looks <- struct{}{}
	defer func() { <-looks }()
	lately.Lock()
	first := slices.Clone(lately.pids)
	lately.Unlock()
	found := C.find(&f, unsafe.SliceData(first), C.int(len(first)))
	if found == 0 {
		return 0, ""
	}
	lately.Lock()
	defer lately.Unlock()
	rest := slices.DeleteFunc(lately.pids, func(p C.int) bool { return p == found })
	lately.pids = slices.Insert(rest[:min(7, len(rest))], 0, found)
	return int(found), pathOf(found)
}

func bytes16(a netip.Addr) (out [16]C.uchar) {
	for i, b := range a.As16() {
		out[i] = C.uchar(b)
	}
	return
}

func pathOf(pid C.int) string {
	path := make([]byte, C.PROC_PIDPATHINFO_MAXSIZE)
	n := C.proc_pidpath(pid, unsafe.Pointer(&path[0]), C.uint32_t(len(path)))
	return string(path[:max(0, int(n))])
}

// behind is the path of the app that a program works for. Safari, and every app that shows pages with the system's own engine,
// leaves the network to a program of the system. What runs in a terminal works for that.
func behind(pid int, _ string) string { return pathOf(C.responsible(C.int(pid))) }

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
