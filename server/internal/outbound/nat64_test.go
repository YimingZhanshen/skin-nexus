package outbound

import (
	"net"
	"testing"
)

func TestPublicIPRejectsNAT64Prefixes(t *testing.T) {
	for _, raw := range []string{
		"64:ff9b::", "64:ff9b::127.0.0.1", "64:ff9b::10.0.0.1",
		"64:ff9b::192.0.2.1", "64:ff9b::ffff:ffff",
		"64:ff9b:1::", "64:ff9b:1:abcd::192.168.0.1", "64:ff9b:1:ffff:ffff:ffff:ffff:ffff",
	} {
		if ip := net.ParseIP(raw); ip == nil || IsPublicIP(ip) {
			t.Errorf("expected valid, blocked address %q", raw)
		}
	}
	for _, raw := range []string{"64:ff9b::1:0:0", "64:ff9b:2::", "2001:db8::1", "192.0.2.1"} {
		if !IsPublicIP(net.ParseIP(raw)) {
			t.Errorf("blocked address outside NAT64 prefixes %q", raw)
		}
	}
}
