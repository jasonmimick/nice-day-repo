//go:build !linux

package main

import "net"

// peerUID is not available without golang.org/x/sys on this system (macOS needs
// LOCAL_PEERCRED), so the socket relies on its private folder alone.
func peerUID(net.Conn) (int, bool) { return 0, false }

const peerCheck = false
