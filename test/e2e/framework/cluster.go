package framework

import (
	"math/rand"
)

// PickDistinctMembers returns count distinct, randomly selected entries from members.
func PickDistinctMembers(members []string, count int) []string {
	idx := rand.Perm(len(members))
	picked := make([]string, count)

	for i := range picked {
		picked[i] = members[idx[i]]
	}

	return picked
}
