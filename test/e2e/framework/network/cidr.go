package network

import (
	"encoding/binary"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

// ipv4ToUint32 parses an IPv4 address string into its big-endian uint32 representation.
func ipv4ToUint32(addr string) (uint32, error) {
	ip := net.ParseIP(addr)
	if ip == nil {
		return 0, fmt.Errorf("Cannot parse address %q", addr)
	}

	ip4 := ip.To4()
	if ip4 == nil {
		return 0, fmt.Errorf("Cannot use non-IPv4 address %q", addr)
	}

	return binary.BigEndian.Uint32(ip4), nil
}

// uint32ToIPv4 formats a big-endian uint32 representation of an IPv4 address back into dotted
// decimal notation.
func uint32ToIPv4(addr uint32) string {
	ip := make(net.IP, net.IPv4len)
	binary.BigEndian.PutUint32(ip, addr)

	return ip.String()
}

// NarrowDHCPv4Range returns a small, fixed-size IPv4 range (".200"-".210") inside cidr's subnet.
func NarrowDHCPv4Range(cidr string) (start, end string, err error) {
	ip, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", "", fmt.Errorf("Cannot parse network address %q: %w", cidr, err)
	}

	ip4 := ip.To4()
	if ip4 == nil {
		return "", "", fmt.Errorf("Cannot use non-IPv4 network address %q", cidr)
	}

	base := ip4.Mask(ipNet.Mask)

	return fmt.Sprintf("%d.%d.%d.200", base[0], base[1], base[2]),
		fmt.Sprintf("%d.%d.%d.210", base[0], base[1], base[2]), nil
}

// AddressInRange reports whether addr falls inside the inclusive range [start, end]. addr, start,
// and end must all be the same address family (all IPv4 or all IPv6); it returns an error
// otherwise.
func AddressInRange(addr, start, end string) (bool, error) {
	a, err := netip.ParseAddr(addr)
	if err != nil {
		return false, fmt.Errorf("Cannot parse address %q: %w", addr, err)
	}

	s, err := netip.ParseAddr(start)
	if err != nil {
		return false, fmt.Errorf("Cannot parse range start %q: %w", start, err)
	}

	e, err := netip.ParseAddr(end)
	if err != nil {
		return false, fmt.Errorf("Cannot parse range end %q: %w", end, err)
	}

	if a.Is4() != s.Is4() || a.Is4() != e.Is4() {
		return false, fmt.Errorf("Cannot compare addresses of different families: %q, %q, %q", addr, start, end)
	}

	return a.Compare(s) >= 0 && a.Compare(e) <= 0, nil
}

// IPv4AddressAt returns the IPv4 address at hostOffset host addresses past cidr's network address,
// e.g. IPv4AddressAt("10.0.0.1/24", 220) returns "10.0.0.220", IPv4AddressAt("10.8.0.0/16", 800)
// returns "10.8.3.32". It is used to pick a fixed, deterministic address (clear of both the
// gateway and any narrowed DHCP range) for a forward's or load balancer's internal listen address.
// It returns an error if hostOffset falls on or outside cidr's network or broadcast address.
func IPv4AddressAt(cidr string, hostOffset int) (string, error) {
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", fmt.Errorf("Cannot parse network address %q: %w", cidr, err)
	}

	networkIP := ipNet.IP.To4()
	maskIP := net.IP(ipNet.Mask).To4()
	if networkIP == nil || maskIP == nil {
		return "", fmt.Errorf("Cannot use non-IPv4 network address %q", cidr)
	}

	networkAddr := binary.BigEndian.Uint32(networkIP)
	mask := binary.BigEndian.Uint32(maskIP)
	broadcastAddr := networkAddr | ^mask

	if hostOffset < 0 {
		return "", fmt.Errorf("Cannot use a negative host offset %d", hostOffset)
	}

	addr := networkAddr + uint32(hostOffset)
	if addr <= networkAddr || addr >= broadcastAddr {
		return "", fmt.Errorf("Cannot use host offset %d: outside %q's usable host address range", hostOffset, cidr)
	}

	return uint32ToIPv4(addr), nil
}

// FirstFreeIPv4 returns the lowest host address inside cidr's subnet (excluding its network and
// broadcast addresses, so a /31 or /32 always errors) that is neither gateway nor within any of
// ranges, each of which must be a "start-end" IPv4 address pair (e.g. as used by ipv4.ovn.ranges).
// cidr may be any valid IPv4 prefix length, not just /24. gateway may be empty to skip that check.
// It returns an error if every address in the subnet is excluded, or if gateway or any entry in
// ranges cannot be parsed.
func FirstFreeIPv4(cidr, gateway string, ranges []string) (string, error) {
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", fmt.Errorf("Cannot parse network address %q: %w", cidr, err)
	}

	networkIP := ipNet.IP.To4()
	maskIP := net.IP(ipNet.Mask).To4()
	if networkIP == nil || maskIP == nil {
		return "", fmt.Errorf("Cannot use non-IPv4 network address %q", cidr)
	}

	networkAddr := binary.BigEndian.Uint32(networkIP)
	mask := binary.BigEndian.Uint32(maskIP)
	broadcastAddr := networkAddr | ^mask

	var gatewayAddr uint32

	hasGateway := gateway != ""
	if hasGateway {
		gatewayAddr, err = ipv4ToUint32(gateway)
		if err != nil {
			return "", fmt.Errorf("Cannot parse gateway address %q: %w", gateway, err)
		}
	}

	type bounds struct{ start, end uint32 }

	excludedRanges := make([]bounds, 0, len(ranges))

	for _, r := range ranges {
		start, end, ok := strings.Cut(r, "-")
		if !ok {
			return "", fmt.Errorf("Cannot parse range %q: expected a \"start-end\" pair", r)
		}

		startAddr, err := ipv4ToUint32(start)
		if err != nil {
			return "", fmt.Errorf("Cannot parse range %q's start address %q: %w", r, start, err)
		}

		endAddr, err := ipv4ToUint32(end)
		if err != nil {
			return "", fmt.Errorf("Cannot parse range %q's end address %q: %w", r, end, err)
		}

		excludedRanges = append(excludedRanges, bounds{startAddr, endAddr})
	}

	for addr := networkAddr + 1; addr < broadcastAddr; addr++ {
		if hasGateway && addr == gatewayAddr {
			continue
		}

		excluded := false

		for _, r := range excludedRanges {
			if addr >= r.start && addr <= r.end {
				excluded = true

				break
			}
		}

		if !excluded {
			return uint32ToIPv4(addr), nil
		}
	}

	return "", fmt.Errorf("Cannot find a free address in %q: every host address is excluded", cidr)
}
