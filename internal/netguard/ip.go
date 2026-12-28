// Package netguard enforces SSRF protections for all user-supplied outbound URLs
// (architecture section 11.1, STORY-06-02, shared with EPIC-11 CIMD).
//
// It imports no internal package other than internal/errs.
package netguard

import (
	"fmt"
	"net/netip"

	"github.com/salacoste/threads-instagram-mcp/internal/errs"
)

var (
	prefixThisNetwork = netip.MustParsePrefix("0.0.0.0/8")
	prefixCGNAT       = netip.MustParsePrefix("100.64.0.0/10")
	prefixReservedV4  = netip.MustParsePrefix("240.0.0.0/4")
	prefixIPv6ULA     = netip.MustParsePrefix("fc00::/7")
	prefixNAT64       = netip.MustParsePrefix("64:ff9b::/96")
	prefixIPv4Trans   = netip.MustParsePrefix("::ffff:0:0:0/96")
	addrAWSMetadataV4 = netip.MustParseAddr("169.254.169.254")
	addrAWSMetadataV6 = netip.MustParseAddr("fd00:ec2::254")
)

// CheckIP rejects loopback, private (RFC 1918 / RFC 4193 ULA), link-local
// unicast/multicast, CGNAT (100.64.0.0/10), unspecified, multicast, reserved,
// cloud metadata, and IPv4-mapped IPv6 equivalents with errs.CodeURLBlocked.
func CheckIP(ip netip.Addr) error {
	if !ip.IsValid() {
		return errs.New(
			errs.CodeURLBlocked,
			"invalid IP address",
			errs.WithDetails{"reason": "address"},
		)
	}

	// Normalize IPv4-mapped IPv6 (e.g. ::ffff:127.0.0.1) and strip any IPv6 zone
	// (e.g. fe80::1%en0) so prefix and class checks always apply.
	clean := ip.Unmap().WithZone("")

	if reason, blocked := isBlockedAddr(clean); blocked {
		return errs.New(
			errs.CodeURLBlocked,
			fmt.Sprintf("address blocked by SSRF policy (%s)", reason),
			errs.WithDetails{"reason": "address", "class": reason},
		)
	}
	return nil
}

func isBlockedAddr(ip netip.Addr) (string, bool) {
	if ip == addrAWSMetadataV4 || ip == addrAWSMetadataV6 {
		return "metadata", true
	}
	if ip.IsUnspecified() {
		return "unspecified", true
	}
	if ip.IsLoopback() {
		return "loopback", true
	}
	if ip.IsPrivate() {
		return "private", true
	}
	if ip.IsLinkLocalUnicast() {
		return "link_local", true
	}
	if ip.IsLinkLocalMulticast() || ip.IsInterfaceLocalMulticast() || ip.IsMulticast() {
		return "multicast", true
	}
	if ip.Is4() {
		if prefixThisNetwork.Contains(ip) {
			return "unspecified", true
		}
		if prefixCGNAT.Contains(ip) {
			return "cgnat", true
		}
		if prefixReservedV4.Contains(ip) {
			return "reserved", true
		}
		return "", false
	}

	// IPv6-specific checks.
	if prefixIPv6ULA.Contains(ip) {
		return "ula", true
	}
	if prefixNAT64.Contains(ip) || prefixIPv4Trans.Contains(ip) {
		b := ip.As16()
		embedded := netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]})
		if reason, blocked := isBlockedAddr(embedded); blocked {
			return reason, true
		}
	}
	return "", false
}
