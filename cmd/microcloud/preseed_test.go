package main

import (
	"errors"
	"net"
	"testing"

	"github.com/canonical/lxd/shared/api"
	"github.com/canonical/lxd/shared/units"
	"github.com/stretchr/testify/suite"

	"github.com/canonical/microcloud/microcloud/api/types"
	"github.com/canonical/microcloud/microcloud/multicast"
	"github.com/canonical/microcloud/microcloud/service"
)

type preseedSuite struct {
	suite.Suite
}

func TestPreseedSuite(t *testing.T) {
	suite.Run(t, new(preseedSuite))
}

func (s *preseedSuite) Test_preseedValidateInvalid() {
	cases := []struct {
		desc    string
		preseed Preseed

		addErr bool
		err    error
	}{
		{
			desc: "No systems",
			preseed: Preseed{
				Systems: nil,
				OVN:     InitNetwork{IPv4Gateway: "10.0.0.1/24", IPv4Range: "10.0.0.100-10.0.0.254", IPv6Gateway: "cafe::1/64"},
				Storage: StorageFilter{
					Local: []DiskFilter{{Find: "abc", FindMin: 0, FindMax: 3, Wipe: false}},
					Ceph:  []DiskFilter{{Find: "def", FindMin: 0, FindMax: 3, Wipe: false}},
				},
			},
			addErr: true,
			err:    errors.New("No systems given"),
		},
		{
			desc: "Duplicate systems",
			preseed: Preseed{
				SessionPassphrase: "foo",
				Initiator:         "n1",
				LookupSubnet:      "10.0.1.0/24",
				Systems:           []System{{Name: "n1"}, {Name: "n1"}},
			},
			addErr: true,
			err:    errors.New(`Duplicate system name "n1"`),
		},
		{
			desc: "Single node preseed",
			preseed: Preseed{
				Initiator:    "n1",
				LookupSubnet: "10.0.1.0/24",
				Systems:      []System{{Name: "n1", UplinkInterface: "eth0", Storage: InitStorage{}}},
				OVN:          InitNetwork{IPv4Gateway: "10.0.0.1/24", IPv4Range: "10.0.0.100-10.0.0.254", IPv6Gateway: "cafe::1/64"},
				Storage: StorageFilter{
					Local: []DiskFilter{{Find: "abc", FindMin: 0, FindMax: 3, Wipe: false}},
					Ceph:  []DiskFilter{{Find: "def", FindMin: 1, FindMax: 3, Wipe: false}},
				},
			},
			addErr: false,
			err:    nil,
		},
		{
			desc: "Missing session passphrase",
			preseed: Preseed{
				Initiator:    "n1",
				LookupSubnet: "10.0.1.0/24",
				Systems:      []System{{Name: "n1"}, {Name: "n2"}},
			},
			addErr: true,
			err:    errors.New(`Missing session passphrase`),
		},
		{
			desc: "Missing initiator's name or address",
			preseed: Preseed{
				Systems: []System{{Name: "n1"}},
			},
			addErr: true,
			err:    errors.New(`Missing initiator's name or address`),
		},
		{
			desc: "Cannot provide both the initiator's name and address",
			preseed: Preseed{
				Initiator:        "n1",
				InitiatorAddress: "1.0.0.1",
				Systems:          []System{{Name: "n1"}},
			},
			addErr: true,
			err:    errors.New(`Cannot provide both the initiator's name and address`),
		},
		{
			desc: "Cannot provide both the initiator's address and lookup subnet",
			preseed: Preseed{
				InitiatorAddress: "1.0.0.1",
				LookupSubnet:     "1.0.0.0/24",
				Systems:          []System{{Name: "n1"}},
			},
			addErr: true,
			err:    errors.New(`Cannot provide both the initiator's address and lookup subnet`),
		},
		{
			desc: "Cannot provide both system address and lookup subnet",
			preseed: Preseed{
				Initiator:    "n1",
				LookupSubnet: "1.0.0.0/24",
				Systems:      []System{{Name: "n1", Address: "1.0.0.1"}},
			},
			addErr: true,
			err:    errors.New(`Cannot provide both the address for system "n1" and the lookup subnet`),
		},
		{
			desc: "Missing initiator address if one system has an address",
			preseed: Preseed{
				Systems: []System{{Name: "n1", Address: "1.0.0.1"}},
			},
			addErr: true,
			err:    errors.New("Missing initiator's name or address"),
		},
		{
			desc: "Missing listen address",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems:           []System{{Name: "n1"}, {Name: "n2", Address: "1.0.0.2"}},
				Storage:           StorageFilter{},
			},
			addErr: true,
			err:    errors.New(`Missing address for system "n1" when the initiator's address is set`),
		},
		{
			desc: "Systems missing name",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems:           []System{{Name: "", UplinkInterface: "eth0", Address: "1.0.0.1"}, {Name: "n2", UplinkInterface: "eth0", Address: "1.0.0.2"}},
				OVN:               InitNetwork{IPv4Gateway: "10.0.0.1/24", IPv4Range: "10.0.0.100-10.0.0.254", IPv6Gateway: "cafe::1/64"},
				Storage: StorageFilter{
					Local: []DiskFilter{{Find: "abc", FindMin: 0, FindMax: 3, Wipe: false}},
					Ceph:  []DiskFilter{{Find: "def", FindMin: 0, FindMax: 3, Wipe: false}},
				},
			},
			addErr: true,
			err:    errors.New("Missing system name"),
		},
		{
			desc: "FindMin too low for ceph filter",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems:           []System{{Name: "n1", Address: "1.0.0.1"}, {Name: "n2", Address: "1.0.0.2"}},
				Storage: StorageFilter{
					Local: []DiskFilter{{Find: "abc", FindMin: 0, FindMax: 3, Wipe: false}},
					Ceph:  []DiskFilter{{Find: "def", FindMin: 0, FindMax: 3, Wipe: false}},
				},
			},
			addErr: true,
			err:    errors.New("Remote storage filter cannot be defined with find_min less than 1"),
		},
		{
			desc: "Ceph direct selection (3) with more systems (4)",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems: []System{
					{Name: "n1", Address: "1.0.0.1", Storage: InitStorage{Ceph: []DirectStorage{{Path: "def"}}}},
					{Name: "n2", Address: "1.0.0.2", Storage: InitStorage{Ceph: []DirectStorage{{Path: "def"}}}},
					{Name: "n3", Address: "1.0.0.3", Storage: InitStorage{Ceph: []DirectStorage{{Path: "def"}}}},
					{Name: "n4", Address: "1.0.0.4"}},
			},
			addErr: false,
			err:    nil,
		},
		{
			desc: "Minimum ceph direct selection (1) with more systems (4)",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems: []System{
					{Name: "n1", Address: "1.0.0.1", Storage: InitStorage{Ceph: []DirectStorage{{Path: "def"}}}},
					{Name: "n2", Address: "1.0.0.2"},
					{Name: "n3", Address: "1.0.0.3"},
					{Name: "n4", Address: "1.0.0.4"}},
			},
			addErr: false,
			err:    nil,
		},
		{
			desc: "Incomplete zfs direct selection",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems:           []System{{Name: "n1", Address: "1.0.0.1", Storage: InitStorage{Local: DirectStorage{Path: "def"}}}, {Name: "n2", Address: "1.0.0.2", Storage: InitStorage{Local: DirectStorage{Path: "def"}}}, {Name: "n3", Address: "1.0.0.3"}},
			},
			addErr: true,
			err:    errors.New("Some systems are missing local storage disks"),
		},
		{
			desc: "Invalid zfs filter constraint",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems:           []System{{Name: "n1", Address: "1.0.0.1"}, {Name: "n2", Address: "1.0.0.2"}},
				Storage: StorageFilter{
					Local: []DiskFilter{{Find: "abc", FindMin: 3, FindMax: 2, Wipe: false}},
				},
			},
			addErr: true,
			err:    errors.New("Invalid local storage filter constraints find_max (2) larger than find_min (3)"),
		},
		{
			desc: "Invalid zfs filter value",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems:           []System{{Name: "n1", Address: "1.0.0.1"}, {Name: "n2", Address: "1.0.0.2"}},
				Storage: StorageFilter{
					Local: []DiskFilter{{Find: "", FindMin: 3, FindMax: 2, Wipe: false}},
				},
			},
			addErr: true,
			err:    errors.New("Received empty local disk filter"),
		},
		{
			desc: "Invalid ceph filter min > max",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems:           []System{{Name: "n1", Address: "1.0.0.1"}, {Name: "n2", Address: "1.0.0.2"}, {Name: "n3", Address: "1.0.0.3"}},
				Storage: StorageFilter{
					Ceph: []DiskFilter{{Find: "def", FindMin: 4, FindMax: 3, Wipe: false}},
				},
			},
			addErr: true,
			err:    errors.New("Invalid remote storage filter constraints find_max (3) must be larger than find_min (4)"),
		},
		{
			desc: "Invalid ceph filter constraints",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems:           []System{{Name: "n1", Address: "1.0.0.1"}, {Name: "n2", Address: "1.0.0.2"}, {Name: "n3", Address: "1.0.0.3"}},
				Storage: StorageFilter{
					Ceph: []DiskFilter{{Find: "", FindMin: 4, FindMax: 3, Wipe: false}},
				},
			},
			addErr: true,
			err:    errors.New("Received empty remote disk filter"),
		},
		{
			desc: "Systems missing interface",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems:           []System{{Name: "n1", Address: "1.0.0.1", UplinkInterface: ""}, {Name: "n2", Address: "1.0.0.2", UplinkInterface: "eth0"}, {Name: "n3", Address: "1.0.0.3", UplinkInterface: "eth0"}},
				OVN:               InitNetwork{IPv4Gateway: "10.0.0.1/24", IPv4Range: "10.0.0.100-10.0.0.254", IPv6Gateway: "cafe::1/64"},
				Storage: StorageFilter{
					Local: []DiskFilter{{Find: "abc", FindMin: 0, FindMax: 3, Wipe: false}},
					Ceph:  []DiskFilter{{Find: "def", FindMin: 3, FindMax: 3, Wipe: false}},
				},
			},
			addErr: true,
			err:    errors.New("Some systems are missing an uplink interface"),
		},
		{
			desc: "OVN IPv4 Ranges with no gateway",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems:           []System{{Name: "n1", Address: "1.0.0.1", UplinkInterface: "eth0"}, {Name: "n2", Address: "1.0.0.2", UplinkInterface: "eth0"}, {Name: "n3", Address: "1.0.0.3", UplinkInterface: "eth0"}},
				OVN:               InitNetwork{IPv4Range: "10.0.0.100-10.0.0.254", IPv6Gateway: "cafe::1/64"},
				Storage: StorageFilter{
					Local: []DiskFilter{{Find: "abc", FindMin: 0, FindMax: 3, Wipe: false}},
					Ceph:  []DiskFilter{{Find: "def", FindMin: 3, FindMax: 3, Wipe: false}},
				},
			},
			addErr: true,
			err:    errors.New("Cannot specify IPv4 range without IPv4 gateway"),
		},
		{
			desc: "Invalid OVN IPv4 Ranges",
			preseed: Preseed{
				SessionPassphrase: "foo",
				InitiatorAddress:  "1.0.0.1",
				Systems:           []System{{Name: "n1", Address: "1.0.0.1", UplinkInterface: "eth0"}, {Name: "n2", Address: "1.0.0.2", UplinkInterface: "eth0"}, {Name: "n3", Address: "1.0.0.3", UplinkInterface: "eth0"}},
				OVN:               InitNetwork{IPv4Gateway: "10.0.0.1/24", IPv4Range: "10.0.0.100,10.0.0.254", IPv6Gateway: "cafe::1/64"},
				Storage: StorageFilter{
					Local: []DiskFilter{{Find: "abc", FindMin: 0, FindMax: 3, Wipe: false}},
					Ceph:  []DiskFilter{{Find: "def", FindMin: 3, FindMax: 3, Wipe: false}},
				},
			},
			addErr: true,
			err:    errors.New("Invalid IPv4 range (must be of the form <ip>-<ip>)"),
		},
	}

	s.T().Log("Preseed init missing local system")
	p := Preseed{SessionPassphrase: "foo", InitiatorAddress: "1.0.0.1", Systems: []System{{Name: "B", Address: "1.0.0.1"}, {Name: "C", Address: "1.0.0.2"}}}
	err := p.validate("A", true)
	s.EqualError(err, "Local MicroCloud must be included in the list of systems when initializing")

	for _, c := range cases {
		s.T().Log(c.desc)

		err := c.preseed.validate("n1", true)
		if c.err == nil {
			s.NoError(err)
		} else {
			s.EqualError(err, c.err.Error())
		}

		s.T().Logf("%s in add mode", c.desc)
		err = c.preseed.validate("n0", false)
		if c.addErr {
			s.EqualError(err, c.err.Error())
		} else {
			s.NoError(err)
		}
	}
}

func (s *preseedSuite) Test_preseedMatchDisksMemory() {
	unit1, err := units.ParseByteSizeString("1MiB")
	s.NoError(err)

	unit2, err := units.ParseByteSizeString("2MiB")
	s.NoError(err)

	disks := []api.ResourcesStorageDisk{{Size: uint64(unit1)}, {Size: uint64(unit2)}}
	filter := DiskFilter{Find: "size == 1MiB"}

	results, err := filter.Match(disks)
	s.NoError(err)

	s.Len(results, 1)
	s.Equal(results[0], disks[0])
}

func (s *preseedSuite) Test_isInitiator() {
	cases := []struct {
		desc        string
		preseed     Preseed
		name        string
		address     string
		isInitiator bool
	}{
		{
			desc:        "System name matches initiator",
			preseed:     Preseed{Initiator: "A"},
			name:        "A",
			isInitiator: true,
		},
		{
			desc:        "System name doesn't match initiator",
			preseed:     Preseed{Initiator: "A"},
			name:        "B",
			isInitiator: false,
		},
		{
			desc:        "System address does match initiator address",
			preseed:     Preseed{InitiatorAddress: "1.0.0.1"},
			address:     "1.0.0.1",
			isInitiator: true,
		},
		{
			desc:        "System address doesn't match initiator address",
			preseed:     Preseed{InitiatorAddress: "1.0.0.1"},
			address:     "1.0.0.2",
			isInitiator: false,
		},
	}

	for _, c := range cases {
		s.T().Log(c.desc)

		s.Equal(c.isInitiator, c.preseed.isInitiator(c.name, c.address))
	}
}

func (s *preseedSuite) Test_isBootstrap() {
	cases := []struct {
		desc        string
		preseed     Preseed
		isBootstrap bool
	}{
		{
			desc:        "Initiator is in the list of systems",
			preseed:     Preseed{Initiator: "A", Systems: []System{{Name: "A"}}},
			isBootstrap: true,
		},
		{
			desc:        "Initiator is not in the list of systems",
			preseed:     Preseed{Initiator: "B", Systems: []System{{Name: "A"}}},
			isBootstrap: false,
		},
		{
			desc:        "Initiator address is in the list of systems",
			preseed:     Preseed{InitiatorAddress: "1.0.0.1", Systems: []System{{Name: "A", Address: "1.0.0.1"}}},
			isBootstrap: true,
		},
		{
			desc:        "Initiator address is not in the list of systems",
			preseed:     Preseed{InitiatorAddress: "1.0.0.2", Systems: []System{{Name: "A", Address: "1.0.0.1"}}},
			isBootstrap: false,
		},
	}

	for _, c := range cases {
		s.T().Log(c.desc)

		s.Equal(c.isBootstrap, c.preseed.isBootstrap())
	}
}

func (s *preseedSuite) Test_address() {
	cases := []struct {
		desc    string
		name    string
		preseed Preseed
		address string
		err     error
	}{
		{
			desc: "Local address is the one specified in preseed",
			name: "A",
			preseed: Preseed{
				Systems: []System{{Name: "A", Address: "1.0.0.1"}},
			},
			address: "1.0.0.1",
		},
		{
			// Assumption that the test system has a `lo` with 127.0.0.0/8.
			// This allows not specifying/creating a custom interface for testing.
			desc: "Local address is the first one from lookup subnet",
			preseed: Preseed{
				LookupSubnet: "127.0.0.0/8",
			},
			address: "127.0.0.1",
		},
		{
			desc: "Failed to parse lookup subnet",
			preseed: Preseed{
				LookupSubnet: "foo",
			},
			err: errors.New("invalid CIDR address: foo"),
		},
		{
			desc: "Failed to find address in non-existing subnet",
			preseed: Preseed{
				LookupSubnet: "1.2.3.0/24",
			},
			err: errors.New(`Failed to determine MicroCloud address within subnet "1.2.3.0/24"`),
		},
	}

	for _, c := range cases {
		s.T().Log(c.desc)

		addr, err := c.preseed.address(c.name)
		if c.err != nil {
			s.Equal(c.err.Error(), err.Error())
		} else {
			s.Equal(c.address, addr)
		}
	}
}

func (s *preseedSuite) Test_cephSystems() {
	cfg := initConfig{
		systems: map[string]InitSystem{
			"n1": {ServerInfo: multicast.ServerInfo{Name: "n1", Services: map[types.ServiceType]string{types.MicroCloud: "3.4", types.LXD: "6.10", types.MicroCeph: "20.2.1"}}},
			"n2": {ServerInfo: multicast.ServerInfo{Name: "n2", Services: map[types.ServiceType]string{types.MicroCloud: "3.4", types.LXD: "6.10"}}},
			"n3": {ServerInfo: multicast.ServerInfo{Name: "n3", Services: map[types.ServiceType]string{types.MicroCloud: "3.4", types.LXD: "6.10", types.MicroCeph: "20.2.1"}}},
		},
	}

	s.Equal(map[string]bool{"n1": true, "n3": true}, cfg.cephSystems())
}

func (s *preseedSuite) Test_existingMemberServices() {
	services := map[types.ServiceType]string{
		types.MicroCloud: "3.4",
		types.LXD:        "6.10",
		types.MicroCeph:  "20.2.1",
	}

	existing := map[types.ServiceType]map[string]string{
		types.MicroCloud: {"n1": "10.0.0.1", "n4": "10.0.0.4"},
		types.LXD:        {"n1": "10.0.0.1", "n4": "10.0.0.4"},
		types.MicroCeph:  {"n1": "10.0.0.1"},
	}

	s.Equal(services, existingMemberServices(existing, services, "n1"))
	s.Equal(map[types.ServiceType]string{
		types.MicroCloud: "3.4",
		types.LXD:        "6.10",
	}, existingMemberServices(existing, services, "n4"))
}

func (s *preseedSuite) Test_validateCephInterfacesForSubnetScoped() {
	cfg := initConfig{
		autoSetup: true,
		systems: map[string]InitSystem{
			"ceph1": {ServerInfo: multicast.ServerInfo{Name: "ceph1", Services: map[types.ServiceType]string{types.MicroCeph: "20.2.1"}}},
			"comp1": {ServerInfo: multicast.ServerInfo{Name: "comp1", Services: map[types.ServiceType]string{types.LXD: "6.10"}}},
		},
	}

	lxdSvc := &service.LXDService{}
	available := map[string]map[string]service.DedicatedInterface{
		"ceph1": {
			"lo": {Network: api.Network{Name: "lo"}, Addresses: []string{"fd2b:5d1a:7c93:300::11/128"}},
		},
		"comp1": {
			"eth0": {Network: api.Network{Name: "eth0"}, Addresses: []string{"fd2b:5d1a:7c93::12/64"}},
		},
	}

	// Non-MicroCeph member without a ceph-internal IP does not fail scoped validation.
	validated, err := cfg.validateCephInterfacesForSubnet(lxdSvc, available, cfg.cephSystems(), "fd2b:5d1a:7c93:300::/64")
	s.NoError(err)
	s.Len(validated, 1)
	s.Contains(validated, "ceph1")

	// Missing IP on a targeted MicroCeph member still fails.
	_, err = cfg.validateCephInterfacesForSubnet(lxdSvc, available, map[string]bool{"ceph1": true, "comp1": true}, "fd2b:5d1a:7c93:300::/64")
	s.Error(err)
	s.ErrorContains(err, `"comp1"`)
}

func (s *preseedSuite) Test_getTargetCephNetworksWithoutMicroCeph() {
	sh := &service.Handler{
		Services: map[types.ServiceType]service.Service{},
	}

	_, _, err := getTargetCephNetworks(sh, nil)
	s.EqualError(err, "Cannot get MicroCeph service")
}

func (s *preseedSuite) Test_askCephNetworkIgnoresNonCephPeer() {
	_, lookupSubnet, err := net.ParseCIDR("fd2b:5d1a:7c93::/64")
	s.NoError(err)

	cfg := initConfig{
		autoSetup:    true,
		lookupSubnet: lookupSubnet,
		systems: map[string]InitSystem{
			"ceph1": {ServerInfo: multicast.ServerInfo{Name: "ceph1", Services: map[types.ServiceType]string{types.MicroCeph: "20.2.1"}}},
			"ceph2": {ServerInfo: multicast.ServerInfo{Name: "ceph2", Services: map[types.ServiceType]string{types.MicroCeph: "20.2.1"}}},
			"comp1": {ServerInfo: multicast.ServerInfo{Name: "comp1", Services: map[types.ServiceType]string{types.LXD: "6.10"}}},
		},
		state: map[string]service.SystemInformation{
			"ceph1": {
				ClusterName: "ceph1",
				AvailableCephInterfaces: map[string]service.DedicatedInterface{
					"lo": {Network: api.Network{Name: "lo"}, Addresses: []string{"fd2b:5d1a:7c93:300::11/128"}},
				},
			},
			"ceph2": {
				ClusterName: "ceph2",
				CephConfig:  map[string]string{"cluster_network": "fd2b:5d1a:7c93:300::/64"},
				AvailableCephInterfaces: map[string]service.DedicatedInterface{
					"lo": {Network: api.Network{Name: "lo"}, Addresses: []string{"fd2b:5d1a:7c93:300::12/128"}},
				},
			},
			"comp1": {
				ClusterName:             "comp1",
				AvailableCephInterfaces: map[string]service.DedicatedInterface{},
			},
		},
	}

	sh := &service.Handler{
		Name: "ceph1",
		Services: map[types.ServiceType]service.Service{
			types.LXD: &service.LXDService{},
		},
	}

	// Non-MicroCeph peer with no Ceph interfaces does not fail or skip validation for existing Ceph network.
	s.NoError(cfg.askCephNetwork(sh))

	// A MicroCeph peer missing the Ceph subnet must still fail validation.
	ceph2State := cfg.state["ceph2"]
	ceph2State.AvailableCephInterfaces = map[string]service.DedicatedInterface{
		"eth0": {Network: api.Network{Name: "eth0"}, Addresses: []string{"fd2b:5d1a:7c93::12/64"}},
	}

	cfg.state["ceph2"] = ceph2State

	err = cfg.askCephNetwork(sh)
	s.Error(err)
	s.ErrorContains(err, `"ceph2"`)
}
