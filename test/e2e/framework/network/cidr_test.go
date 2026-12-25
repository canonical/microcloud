package network

import (
	"testing"
)

func TestIPv4AddressAt(t *testing.T) {
	tests := []struct {
		name       string
		cidr       string
		hostOffset int
		want       string
		wantErr    bool
	}{
		{name: "mid-range offset in a /24", cidr: "10.0.0.1/24", hostOffset: 220, want: "10.0.0.220"},
		{name: "lowest usable offset in a /24", cidr: "10.0.0.1/24", hostOffset: 1, want: "10.0.0.1"},
		{name: "highest usable offset in a /24", cidr: "10.0.0.1/24", hostOffset: 254, want: "10.0.0.254"},
		{
			name:       "offset crosses into a different /24 slice of a /16",
			cidr:       "10.8.0.0/16",
			hostOffset: 800,
			want:       "10.8.3.32",
		},
		{name: "offset 0 is the network address and errors", cidr: "10.0.0.0/24", hostOffset: 0, wantErr: true},
		{name: "offset at the broadcast address errors", cidr: "10.0.0.0/24", hostOffset: 255, wantErr: true},
		{name: "negative offset errors", cidr: "10.0.0.0/24", hostOffset: -1, wantErr: true},
		{name: "malformed CIDR errors", cidr: "not-a-cidr", hostOffset: 1, wantErr: true},
		{name: "IPv6 CIDR errors", cidr: "fd00::/64", hostOffset: 1, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := IPv4AddressAt(tt.cidr, tt.hostOffset)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got address %q", got)
				}

				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAddressInRange(t *testing.T) {
	tests := []struct {
		name    string
		addr    string
		start   string
		end     string
		want    bool
		wantErr bool
	}{
		{name: "strictly between bounds", addr: "10.0.0.5", start: "10.0.0.1", end: "10.0.0.10", want: true},
		{name: "exactly at start bound (inclusive)", addr: "10.0.0.1", start: "10.0.0.1", end: "10.0.0.10", want: true},
		{name: "exactly at end bound (inclusive)", addr: "10.0.0.10", start: "10.0.0.1", end: "10.0.0.10", want: true},
		{name: "below start bound", addr: "10.0.0.0", start: "10.0.0.1", end: "10.0.0.10", want: false},
		{name: "above end bound", addr: "10.0.0.11", start: "10.0.0.1", end: "10.0.0.10", want: false},
		{name: "single-address range matches", addr: "10.0.0.5", start: "10.0.0.5", end: "10.0.0.5", want: true},
		{name: "single-address range misses", addr: "10.0.0.6", start: "10.0.0.5", end: "10.0.0.5", want: false},
		{
			name: "IPv6 addresses within range",
			addr: "fd00::5", start: "fd00::1", end: "fd00::10",
			want: true,
		},
		{
			name:    "mismatched address families errors",
			addr:    "10.0.0.5",
			start:   "fd00::1",
			end:     "fd00::10",
			wantErr: true,
		},
		{name: "malformed addr errors", addr: "not-an-address", start: "10.0.0.1", end: "10.0.0.10", wantErr: true},
		{name: "malformed start errors", addr: "10.0.0.5", start: "not-an-address", end: "10.0.0.10", wantErr: true},
		{name: "malformed end errors", addr: "10.0.0.5", start: "10.0.0.1", end: "not-an-address", wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := AddressInRange(tt.addr, tt.start, tt.end)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got %v", got)
				}

				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if got != tt.want {
				t.Fatalf("got %v, want %v", got, tt.want)
			}
		})
	}
}

func TestFirstFreeIPv4(t *testing.T) {
	tests := []struct {
		name    string
		cidr    string
		gateway string
		ranges  []string
		want    string
		wantErr bool
	}{
		{
			name: "no gateway, no ranges returns lowest host address",
			cidr: "10.0.0.0/24",
			want: "10.0.0.1",
		},
		{
			name:    "gateway and range in a different /24 slice of a /16 are still honored",
			cidr:    "10.8.0.0/16",
			gateway: "10.8.1.1",
			ranges:  []string{"10.8.1.10-10.8.1.20"},
			want:    "10.8.0.1",
		},
		{
			name:    "gateway and range affecting the low end of a /16",
			cidr:    "10.8.0.0/16",
			gateway: "10.8.0.1",
			ranges:  []string{"10.8.0.2-10.8.0.5"},
			want:    "10.8.0.6",
		},
		{
			name:    "exhausting an entire /24 slice of a /16 spills into the next /24",
			cidr:    "10.8.0.0/16",
			gateway: "10.8.0.1",
			ranges:  []string{"10.8.0.2-10.8.0.255"},
			want:    "10.8.1.0",
		},
		{
			name:    "/28 with gateway and a range consuming most of it",
			cidr:    "10.1.123.0/28",
			gateway: "10.1.123.1",
			ranges:  []string{"10.1.123.2-10.1.123.13"},
			want:    "10.1.123.14",
		},
		{
			name:    "/30 with one of its two usable hosts excluded",
			cidr:    "10.1.123.0/30",
			gateway: "10.1.123.1",
			want:    "10.1.123.2",
		},
		{
			name:    "/30 with both of its two usable hosts excluded errors",
			cidr:    "10.1.123.0/30",
			gateway: "10.1.123.1",
			ranges:  []string{"10.1.123.2-10.1.123.2"},
			wantErr: true,
		},
		{
			name:    "/31 has no usable host addresses",
			cidr:    "10.1.123.0/31",
			wantErr: true,
		},
		{
			name:    "/32 has no usable host addresses",
			cidr:    "10.1.123.0/32",
			wantErr: true,
		},
		{
			name:   "overlapping ranges in the list, not necessarily given in address order",
			cidr:   "10.1.123.0/28",
			ranges: []string{"10.1.123.4-10.1.123.6", "10.1.123.1-10.1.123.3"},
			want:   "10.1.123.7",
		},
		{
			// A single range's own start and end are not swapped if given in reverse order: it is
			// treated as [start, end] literally, so start > end never matches any address and
			// excludes nothing, rather than being normalized into the equivalent forward range.
			// This documents FirstFreeIPv4's actual behavior, matching AddressInRange's.
			name:   "a single range with start after end excludes nothing",
			cidr:   "10.1.123.0/28",
			ranges: []string{"10.1.123.1-10.1.123.1", "10.1.123.6-10.1.123.2"},
			want:   "10.1.123.2",
		},
		{
			name:    "malformed range errors",
			cidr:    "10.1.123.0/28",
			ranges:  []string{"no-hyphen-here"},
			wantErr: true,
		},
		{
			name:    "range with unparsable bound errors",
			cidr:    "10.1.123.0/28",
			ranges:  []string{"not-an-address-10.1.123.5"},
			wantErr: true,
		},
		{
			name:    "malformed gateway errors",
			cidr:    "10.1.123.0/28",
			gateway: "not-an-address",
			wantErr: true,
		},
		{
			name:    "malformed CIDR errors",
			cidr:    "not-a-cidr",
			wantErr: true,
		},
		{
			name:    "IPv6 CIDR errors",
			cidr:    "fd00::/64",
			wantErr: true,
		},
		{
			name:    "/8 with gateway and range near the start",
			cidr:    "10.0.0.0/8",
			gateway: "10.0.0.1",
			ranges:  []string{"10.0.0.2-10.0.0.4"},
			want:    "10.0.0.5",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := FirstFreeIPv4(tt.cidr, tt.gateway, tt.ranges)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("expected an error, got address %q", got)
				}

				return
			}

			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}

			if got != tt.want {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}
