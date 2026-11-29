package usage

import (
	"net"
	"strings"

	"github.com/oh-my-cpa/oh-my-cpa/internal/security"
)

// ClientAddress names the caller behind one stored request record.
//
// The stored peer is the address the gateway accepted, which behind a tunnel is the
// connector's loopback rather than the caller. A gateway that trusts its connector
// resolves the caller from the forwarded headers, and ingestion keeps that address, so
// a stored peer that is not loopback is already the answer and is returned unchanged.
//
// Records written before that resolution existed kept only the loopback peer. For those
// the caller is the last valid hop of the stored X-Forwarded-For chain: every proxy
// appends the peer it accepted to the chain it forwards, so the rightmost entry is the
// one the outermost trusted proxy observed, and entries a caller wrote itself sit to
// its left. A chain that reached security.MaxForwardedForHops cannot distinguish a full
// chain from one truncated at ingestion, so it falls back to the stored loopback peer.
func ClientAddress(clientIP, forwardedFor string) string {
	clientIP = strings.TrimSpace(clientIP)
	if clientIP == "" {
		return ""
	}
	normalizedPeer := security.NormalizeClientIP(clientIP)
	if normalizedPeer == nil {
		return clientIP
	}
	if !isLoopbackAddress(*normalizedPeer) {
		return *normalizedPeer
	}
	if hop := lastForwardedHop(forwardedFor); hop != "" {
		return hop
	}
	return *normalizedPeer
}

func isLoopbackAddress(address string) bool {
	parsed := net.ParseIP(address)
	return parsed != nil && parsed.IsLoopback()
}

func lastForwardedHop(forwardedFor string) string {
	validHops := 0
	lastHop := ""
	for _, part := range strings.Split(forwardedFor, ",") {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		normalized := security.NormalizeClientIP(trimmed)
		if normalized == nil {
			// A malformed rightmost entry cannot be trusted; clearing the
			// candidate stops an earlier caller-supplied hop from taking over.
			lastHop = ""
			continue
		}
		validHops++
		if validHops >= security.MaxForwardedForHops {
			return ""
		}
		lastHop = *normalized
	}
	return lastHop
}
