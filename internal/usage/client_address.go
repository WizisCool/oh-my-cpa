package usage

import (
	"net"
	"strings"
)

// ClientAddress names the caller behind one stored request record.
//
// The stored peer is the address the gateway accepted, which behind a tunnel is the
// connector's loopback rather than the caller. A gateway that trusts its connector
// resolves the caller from the forwarded headers, and ingestion keeps that address, so
// a stored peer that is not loopback is already the answer and is returned unchanged.
//
// Records written before that resolution existed kept only the loopback peer. For those
// the caller is the last hop of the stored X-Forwarded-For chain: every proxy appends the
// peer it accepted to the chain it forwards, so the rightmost entry is the one the
// outermost trusted proxy observed, and entries a caller wrote itself sit to its left.
func ClientAddress(clientIP, forwardedFor string) string {
	clientIP = strings.TrimSpace(clientIP)
	if !isLoopbackAddress(clientIP) {
		return clientIP
	}
	if hop := lastForwardedHop(forwardedFor); hop != "" {
		return hop
	}
	return clientIP
}

func isLoopbackAddress(address string) bool {
	parsed := net.ParseIP(strings.Trim(address, "[]"))
	return parsed != nil && parsed.IsLoopback()
}

func lastForwardedHop(forwardedFor string) string {
	hops := strings.Split(forwardedFor, ",")
	for index := len(hops) - 1; index >= 0; index-- {
		if hop := strings.TrimSpace(hops[index]); hop != "" {
			return hop
		}
	}
	return ""
}
