package main

import (
	"fmt"
	"github.com/labstack/echo/v4"
	"net"
	"strings"
)

// Only explicitly configured proxy ranges may supply forwarded client addresses.
func configuredIPExtractor(cidrs string) (echo.IPExtractor, error) {
	if strings.TrimSpace(cidrs) == "" {
		return echo.ExtractIPDirect(), nil
	}
	options := []echo.TrustOption{echo.TrustLoopback(false), echo.TrustLinkLocal(false), echo.TrustPrivateNet(false)}
	for _, value := range strings.Split(cidrs, ",") {
		_, network, err := net.ParseCIDR(strings.TrimSpace(value))
		if err != nil {
			return nil, fmt.Errorf("invalid trusted proxy CIDR %q", value)
		}
		options = append(options, echo.TrustIPRange(network))
	}
	return echo.ExtractIPFromXFFHeader(options...), nil
}
