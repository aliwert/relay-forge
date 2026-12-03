package endpoints

import (
	"errors"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

var (
	ErrInvalidURL         = errors.New("invalid endpoint URL")
	ErrInvalidEventTypes  = errors.New("invalid event types")
	ErrInvalidDescription = errors.New("invalid description")
	ErrInvalidStatus      = errors.New("invalid endpoint status")
)

const (
	maxURLLength         = 2048
	maxDescriptionLength = 500
	maxEventTypes        = 50
	maxEventTypeLength   = 128
)

var eventTypePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
var hostnamePattern = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)

func ValidateURL(raw string) (string, error) {
	return validateURL(raw, false)
}

func ValidateURLWithScheme(raw string, allowHTTP bool) (string, error) {
	return validateURL(raw, allowHTTP)
}

func validateURL(raw string, allowHTTP bool) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > maxURLLength {
		return "", ErrInvalidURL
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Opaque != "" || parsed.User != nil || parsed.Fragment != "" {
		return "", ErrInvalidURL
	}
	expectedPort := "443"
	switch strings.ToLower(parsed.Scheme) {
	case "https":
	case "http":
		if !allowHTTP {
			return "", ErrInvalidURL
		}
		expectedPort = "80"
	default:
		return "", ErrInvalidURL
	}
	hostname := parsed.Hostname()
	if hostname == "" || strings.EqualFold(hostname, "localhost") || net.ParseIP(hostname) != nil {
		return "", ErrInvalidURL
	}
	if !hostnamePattern.MatchString(hostname) || strings.Contains(hostname, "..") {
		return "", ErrInvalidURL
	}
	if port := parsed.Port(); port != "" && port != expectedPort {
		return "", ErrInvalidURL
	}
	return parsed.String(), nil
}

func ValidateEventTypes(values []string) ([]string, error) {
	if len(values) == 0 || len(values) > maxEventTypes {
		return nil, ErrInvalidEventTypes
	}
	seen := make(map[string]bool, len(values))
	result := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if len(value) > maxEventTypeLength || !eventTypePattern.MatchString(value) {
			return nil, ErrInvalidEventTypes
		}
		if seen[value] {
			continue
		}
		seen[value] = true
		result = append(result, value)
	}
	sort.Strings(result)
	return result, nil
}

func ValidateDescription(value string) (string, error) {
	value = strings.TrimSpace(value)
	if len(value) > maxDescriptionLength {
		return "", ErrInvalidDescription
	}
	return value, nil
}

func ValidStatus(value string) bool {
	return value == StatusActive || value == StatusDisabled
}
