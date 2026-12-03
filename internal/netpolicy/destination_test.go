package netpolicy

import (
	"context"
	"errors"
	"net"
	"testing"
)

type resolverFunc func(ctx context.Context, host string) ([]net.IPAddr, error)

func (f resolverFunc) LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error) {
	return f(ctx, host)
}

func staticIPs(values ...string) resolverFunc {
	return func(context.Context, string) ([]net.IPAddr, error) {
		result := make([]net.IPAddr, 0, len(values))
		for _, value := range values {
			result = append(result, net.IPAddr{IP: net.ParseIP(value)})
		}
		return result, nil
	}
}

func TestValidateDestination(t *testing.T) {
	ctx := context.Background()
	public := staticIPs("93.184.216.34")

	destination, err := Validate(ctx, "https://customer.example/webhooks", false, public)
	if err != nil || destination.IP.String() != "93.184.216.34" || destination.Port != "443" {
		t.Fatalf("public destination = %+v, %v", destination, err)
	}

	blocked := []struct {
		url      string
		resolver resolverFunc
	}{
		{"https://customer.example/hook", staticIPs("127.0.0.1")},
		{"https://customer.example/hook", staticIPs("169.254.169.254")},
		{"https://customer.example/hook", staticIPs("93.184.216.34", "10.0.0.5")},
	}
	for _, test := range blocked {
		if _, err := Validate(ctx, test.url, false, test.resolver); !errors.Is(err, ErrBlockedDestination) {
			t.Errorf("%s: error = %v, want ErrBlockedDestination", test.url, err)
		}
	}

	invalid := []string{
		"http://customer.example/hook",
		"https://customer.example:8443/hook",
		"https://user:pass@customer.example/hook",
		"https://customer.example/hook#fragment",
		"https://localhost/hook",
		"https://127.0.0.1/hook",
		"not-a-url",
	}
	for _, raw := range invalid {
		if _, err := Validate(ctx, raw, false, public); !errors.Is(err, ErrInvalidDestination) {
			t.Errorf("%s: error = %v, want ErrInvalidDestination", raw, err)
		}
	}

	if _, err := Validate(ctx, "http://customer.example/hook", true, public); err != nil {
		t.Errorf("explicit HTTP destination rejected: %v", err)
	}
}
