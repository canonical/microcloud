package api

import (
	"fmt"
	"testing"

	cephTypes "github.com/canonical/microceph/microceph/api/types"
	"github.com/stretchr/testify/require"
)

func makeCephDisks(perMember map[string]int) cephTypes.Disks {
	var disks cephTypes.Disks
	var osd int64
	for member, count := range perMember {
		for range count {
			disks = append(disks, cephTypes.Disk{
				OSD:      osd,
				Path:     fmt.Sprintf("/dev/sd%d", osd),
				Location: member,
			})
			osd++
		}
	}

	return disks
}

func TestCephPoolReplicationUpdate(t *testing.T) {
	cases := []struct {
		name       string
		disks      cephTypes.Disks
		pools      []cephTypes.Pool
		memberName string
		expected   *cephTypes.PoolPut
	}{
		{
			name: "Remaining OSDs exceed Ceph max default size and satisfy pools",
			disks: makeCephDisks(map[string]int{
				"micro01": 5,
				"micro02": 5,
				"micro03": 5,
				"micro04": 5,
				"micro05": 5,
			}),
			pools: []cephTypes.Pool{
				{Pool: ".mgr", Size: 3},
				{Pool: "lxd_remote", Size: 3},
			},
			memberName: "micro05",
			expected:   nil,
		},
		{
			name: "Remaining OSDs satisfy existing pools without exceeding max",
			disks: makeCephDisks(map[string]int{
				"micro01": 1,
				"micro02": 1,
				"micro03": 1,
				"micro04": 1,
				"micro05": 1,
			}),
			pools: []cephTypes.Pool{
				{Pool: ".mgr", Size: 3},
				{Pool: "lxd_remote", Size: 3},
			},
			memberName: "micro05",
			expected:   nil,
		},
		{
			name: "Remaining OSDs drop below pool size from 3 to 2",
			disks: makeCephDisks(map[string]int{
				"micro01": 1,
				"micro02": 1,
				"micro03": 1,
			}),
			pools: []cephTypes.Pool{
				{Pool: ".mgr", Size: 3},
				{Pool: "lxd_remote", Size: 3},
			},
			memberName: "micro03",
			expected: &cephTypes.PoolPut{
				Pools: []string{".mgr", "lxd_remote"},
				Size:  2,
			},
		},
		{
			name: "Remaining OSDs drop below pool size from 2 to 1",
			disks: makeCephDisks(map[string]int{
				"micro01": 1,
				"micro02": 1,
			}),
			pools: []cephTypes.Pool{
				{Pool: ".mgr", Size: 2},
				{Pool: "lxd_remote", Size: 2},
			},
			memberName: "micro02",
			expected: &cephTypes.PoolPut{
				Pools: []string{".mgr", "lxd_remote"},
				Size:  1,
			},
		},
		{
			name: "Mixed pool sizes updates only pools exceeding remaining OSDs",
			disks: makeCephDisks(map[string]int{
				"micro01": 1,
				"micro02": 1,
				"micro03": 1,
				"micro04": 1,
			}),
			pools: []cephTypes.Pool{
				{Pool: ".mgr", Size: 3},
				{Pool: "custom_pool", Size: 4},
			},
			memberName: "micro04",
			expected: &cephTypes.PoolPut{
				Pools: []string{"custom_pool"},
				Size:  3,
			},
		},
		{
			name: "No pools exist and remaining OSDs meet default size",
			disks: makeCephDisks(map[string]int{
				"micro01": 2,
				"micro02": 2,
				"micro03": 2,
			}),
			pools:      nil,
			memberName: "micro03",
			expected:   nil,
		},
		{
			name: "No pools exist and remaining OSDs drop to 2",
			disks: makeCephDisks(map[string]int{
				"micro01": 1,
				"micro02": 1,
				"micro03": 1,
			}),
			pools:      nil,
			memberName: "micro03",
			expected: &cephTypes.PoolPut{
				Pools: []string{""},
				Size:  2,
			},
		},
		{
			name: "No pools exist and remaining OSDs drop to 1",
			disks: makeCephDisks(map[string]int{
				"micro01": 1,
				"micro02": 1,
			}),
			pools:      nil,
			memberName: "micro02",
			expected: &cephTypes.PoolPut{
				Pools: []string{""},
				Size:  1,
			},
		},
		{
			name: "Existing pools fit within remaining OSDs below default size",
			disks: makeCephDisks(map[string]int{
				"micro01": 1,
				"micro02": 1,
				"micro03": 1,
			}),
			pools: []cephTypes.Pool{
				{Pool: ".mgr", Size: 2},
				{Pool: "custom_pool", Size: 2},
			},
			memberName: "micro03",
			expected: &cephTypes.PoolPut{
				Pools: []string{""},
				Size:  2,
			},
		},
		{
			name: "Zero remaining OSDs returns nil",
			disks: makeCephDisks(map[string]int{
				"micro01": 1,
			}),
			pools: []cephTypes.Pool{
				{Pool: ".mgr", Size: 1},
			},
			memberName: "micro01",
			expected:   nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			actual := cephPoolReplicationUpdate(tc.disks, tc.pools, tc.memberName)
			require.Equal(t, tc.expected, actual)
		})
	}
}
