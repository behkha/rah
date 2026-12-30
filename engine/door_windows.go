package engine

import "golang.org/x/sys/windows"

const addrInUse = windows.WSAEADDRINUSE // Windows has a number of its own for it
