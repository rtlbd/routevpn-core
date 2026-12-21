package vpn

import (
	"slices"
	"testing"

	"github.com/google/uuid"
)

// TestRendezvous: the order is a permutation, the same for a device
// whatever order the nodes come in, and spreads devices over the nodes.
func TestRendezvous(t *testing.T) {
	nodes := []uuid.UUID{uuid.New(), uuid.New(), uuid.New(), uuid.New()}
	first := map[uuid.UUID]int{}
	for range 4000 {
		dev := uuid.New()
		a := rendezvous(dev, nodes)
		b := rendezvous(dev, []uuid.UUID{nodes[3], nodes[1], nodes[0], nodes[2]})
		if !slices.Equal(a, b) || len(a) != len(nodes) {
			t.Fatalf("order depends on the input: %v %v", a, b)
		}
		for _, n := range nodes {
			if !slices.Contains(a, n) {
				t.Fatalf("not a permutation: %v", a)
			}
		}
		first[a[0]]++
	}
	for _, n := range nodes {
		if first[n] < 800 || first[n] > 1200 {
			t.Fatalf("uneven spread: %v", first)
		}
	}
	// Removing a node moves only the devices that had it first.
	dev := uuid.New()
	a := rendezvous(dev, nodes)
	if b := rendezvous(dev, slices.DeleteFunc(slices.Clone(nodes), func(n uuid.UUID) bool { return n == a[1] })); b[0] != a[0] {
		t.Fatal("removing another node moved the device")
	}
}
