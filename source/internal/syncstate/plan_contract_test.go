//go:build acceptance

package syncstate

import "testing"

func TestPlanDownloadsWinnersOnly(t *testing.T) {
	local := []Versioned{v(1, "node-a", "a")}
	remote := []Versioned{v(2, "node-b", "b")}
	p, e := Plan(local, remote)
	if e != nil || len(p) != 1 || p[0] != remote[0] {
		t.Fatalf("plan %v %v", p, e)
	}
	if local[0].Version != 1 {
		t.Fatal("plan mutated input")
	}
	p, e = Plan(remote, remote)
	if e != nil || len(p) != 0 {
		t.Fatalf("identical copy planned %v %v", p, e)
	}
}
func TestPlanRejectsDuplicateNames(t *testing.T) {
	r := []Versioned{v(1, "node-a", "a"), v(2, "node-b", "b")}
	if _, e := Plan(nil, r); e == nil {
		t.Fatal("duplicate remote names accepted")
	}
}
