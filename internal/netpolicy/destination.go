package netpolicy

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
)

var (
	ErrInvalidDestination = errors.New("invalid destination")
	ErrBlockedDestination = errors.New("blocked destination")
	ErrResolutionFailed   = errors.New("destination resolution failed")
)

const maxURLLength = 2048

var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)

type Resolver interface {
	LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
}

type Destination struct {
	Hostname string
	Port     string
	IP       netip.Addr
	Scheme   string
	URL      *url.URL
}

func Validate(ctx context.Context, rawURL string, allowHTTP bool, resolver Resolver) (Destination, error) {
	raw := strings.TrimSpace(rawURL)
	if raw == "" || len(raw) > maxURLLength {
		return Destination{}, ErrInvalidDestination
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" || parsed.User != nil || parsed.Fragment != "" {
		return Destination{}, ErrInvalidDestination
	}
	hostname := parsed.Hostname()
	if hostname == "" || strings.EqualFold(hostname, "localhost") || net.ParseIP(hostname) != nil ||
		!hostnamePattern.MatchString(hostname) || strings.Contains(hostname, "..") {
		return Destination{}, ErrInvalidDestination
	}

	port := parsed.Port()
	switch strings.ToLower(parsed.Scheme) {
	case "https":
		if port == "" {
			port = "443"
		}
		if port != "443" {
			return Destination{}, ErrInvalidDestination
		}
	case "http":
		if !allowHTTP {
			return Destination{}, ErrInvalidDestination
		}
		if port == "" {
			port = "80"
		}
		if port != "80" {
			return Destination{}, ErrInvalidDestination
		}
	default:
		return Destination{}, ErrInvalidDestination
	}

	if resolver == nil {
		resolver = net.DefaultResolver
	}
	addresses, err := resolver.LookupIPAddr(ctx, hostname)
	if err != nil {
		return Destination{}, ErrResolutionFailed
	}
	if len(addresses) == 0 {
		return Destination{}, ErrResolutionFailed
	}

	var selected netip.Addr
	for _, address := range addresses {
		if IsProhibited(address.IP) {
			return Destination{}, ErrBlockedDestination
		}
		addr, ok := netip.AddrFromSlice(address.IP)
		if !ok {
			return Destination{}, ErrBlockedDestination
		}
		selected = addr.Unmap()
	}
	return Destination{Hostname: hostname, Port: port, IP: selected, Scheme: strings.ToLower(parsed.Scheme), URL: parsed}, nil
}
