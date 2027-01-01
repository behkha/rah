package engine

import (
	"net"
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

// dialEcho opens the way for pings to one server over the given network card. On a Mac every program may have one.
func dialEcho(to net.IP, iface string) (net.Conn, error) {
	syscall.ForkLock.RLock()
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM, unix.IPPROTO_ICMP)
	if err == nil {
		unix.CloseOnExec(fd)
	}
	syscall.ForkLock.RUnlock()
	if err != nil {
		return nil, err
	}
	f := os.NewFile(uintptr(fd), "pings")
	defer f.Close() // what is returned is a copy
	if iface != "" {
		ifi, err := net.InterfaceByName(iface)
		if err != nil {
			return nil, err
		}
		if err := unix.SetsockoptInt(fd, unix.IPPROTO_IP, unix.IP_BOUND_IF, ifi.Index); err != nil {
			return nil, err
		}
	}
	for _, o := range []int{unix.SO_RCVBUF, unix.SO_SNDBUF} {
		for room := 4 << 20; room >= 256<<10 && unix.SetsockoptInt(fd, unix.SOL_SOCKET, o, room) != nil; room /= 2 { // a Mac may allow less
		}
	}
	if err := unix.Connect(fd, &unix.SockaddrInet4{Addr: [4]byte(to.To4())}); err != nil {
		return nil, err
	}
	return net.FileConn(f)
}
