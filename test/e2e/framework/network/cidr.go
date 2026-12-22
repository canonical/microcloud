package network

import (
	"fmt"
	"net"
	"net/netip"
)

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

// IPv4AddressAt returns the IPv4 address at hostOctet inside cidr's /24 subnet, e.g.
// IPv4AddressAt("10.0.0.1/24", 220) returns "10.0.0.220". It is used to pick a fixed, deterministic
// address (clear of both the gateway and any narrowed DHCP range) for a forward's or load
// balancer's internal listen address.
func IPv4AddressAt(cidr string, hostOctet int) (string, error) {
	_, ipNet, err := net.ParseCIDR(cidr)
	if err != nil {
		return "", fmt.Errorf("Cannot parse network address %q: %w", cidr, err)
	}

	base := ipNet.IP.To4()
	if base == nil {
		return "", fmt.Errorf("Cannot use non-IPv4 network address %q", cidr)
	}

	return fmt.Sprintf("%d.%d.%d.%d", base[0], base[1], base[2], hostOctet), nil
}
