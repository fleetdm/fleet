package publicip

import (
	"context"
	"fmt"
	"net"
)

type key int

const ipKey key = 0

// NewContext returns a new context carrying the current remote ip.
func NewContext(ctx context.Context, ip string) context.Context {
	return context.WithValue(ctx, ipKey, ip)
}

// FromContext extracts the remote ip from context if present.
func FromContext(ctx context.Context) string {
	ip, ok := ctx.Value(ipKey).(string)
	if !ok {
		return ""
	}
	return ip
}

// ValidFromContext returns the remote ip from context if it is a valid IP address.
// It returns "" if no ip is present, and "" with an error if the value is not an IP.
func ValidFromContext(ctx context.Context) (string, error) {
	ip := FromContext(ctx)
	if ip == "" {
		return "", nil
	}
	if net.ParseIP(ip) == nil {
		return "", fmt.Errorf("expected an IP address, got %s", ip)
	}
	return ip, nil
}
