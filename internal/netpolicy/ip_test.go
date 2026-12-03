package netpolicy

import (
	"net"
	"testing"
)

func TestIsProhibited(t *testing.T) {
	blocked := []string{
		"127.0.0.1", "10.0.0.1", "172.16.0.1", "192.168.1.1",
		"169.254.169.254", "169.254.170.2", "100.100.100.200",
		"0.0.0.0", "100.64.0.1", "192.0.2.1", "198.18.0.1",
		"224.0.0.1", "240.0.0.1", "255.255.255.255",
		"::1", "::", "fc00::1", "fe80::1", "ff02::1", "2001:db8::1",
		"::ffff:127.0.0.1", "::ffff:169.254.169.254",
	}
	for _, raw := range blocked {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("invalid test address %q", raw)
		}
		if !IsProhibited(ip) {
			t.Errorf("address %s was allowed", raw)
		}
	}

	allowed := []string{"93.184.216.34", "8.8.8.8", "1.1.1.1", "2606:4700::1111"}
	for _, raw := range allowed {
		ip := net.ParseIP(raw)
		if ip == nil {
			t.Fatalf("invalid test address %q", raw)
		}
		if IsProhibited(ip) {
			t.Errorf("public address %s was blocked", raw)
		}
	}
}
