package core

import (
	"net"
	"strconv"
	"time"
)

// LocalListenHost is where a bridge server listens when config names no host: this machine only.
// Listening on all interfaces is what makes Windows Firewall pop its "allow access" window, again
// for every new program path (an update, a rebuilt test binary); a loopback listener never does.
// Remote access stays an explicit choice: host = "0.0.0.0", "::" or a real address (Tailscale IP)
// is used as written.
func LocalListenHost(host string) string {
	if host == "" {
		return "127.0.0.1"
	}
	return host
}

// loopbackTaken: something on this machine already answers on port at 127.0.0.1 or [::1]. A
// wildcard listener answers there too, so this sees it without binding the wildcard address
// ourselves (that bind alone is enough for the Windows Firewall prompt).
func loopbackTaken(port int) bool {
	for _, host := range []string{"127.0.0.1", "::1"} {
		c, err := net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(port)), 300*time.Millisecond)
		if err == nil {
			c.Close()
			return true
		}
	}
	return false
}
