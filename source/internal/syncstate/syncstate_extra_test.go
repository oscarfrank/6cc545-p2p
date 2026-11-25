package syncstate

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"example.edu/6cc545/cw1/internal/storage"
)

func mk(name string, version uint64, writer, digestByte string, size int64) Versioned {
	return Versioned{Metadata: storage.Metadata{Name: name, Size: size, SHA256: strings.Repeat(digestByte, 64)},
		Version: version, WriterID: writer}
}

// The workbook's conflict reasoning exercise: A(4,node-a,X),
// B(4,node-b,Y), C(5,node-a,Z) and the equivocating D(5,node-a,W).
// B outranks A by writer; C outranks both by version; D against C is
// equivocation, not a tie. Reversing arrival order never changes the
// winner.
func TestWorkbookConflictExercise(t *testing.T) {
	A := mk("f.txt", 4, "node-a", "1", 3)
	B := mk("f.txt", 4, "node-b", "2", 3)
	C := mk("f.txt", 5, "node-a", "3", 3)
	D := mk("f.txt", 5, "node-a", "4", 3)

	pairs := []struct {
		a, b Versioned
		want int
	}{
		{A, B, -1}, // same version, node-b wins lexically
		{A, C, -1}, // C's version is greater
		{B, C, -1},
	}
	for _, p := range pairs {
		got, err := Compare(p.a, p.b)
		if err != nil || got != p.want {
			t.Fatalf("Compare(%v) = %d, %v; want %d", p, got, err, p.want)
		}
		back, err := Compare(p.b, p.a)
		if err != nil || back != -p.want {
			t.Fatalf("reversed arrival order changed the winner: %d, %v", back, err)
		}
	}
	// C and D: same writer, same version, different content
	if _, err := Compare(C, D); !errors.Is(err, ErrEquivocation) {
		t.Fatalf("C vs D should be equivocation, got %v", err)
	}
	if _, err := Compare(D, C); !errors.Is(err, ErrEquivocation) {
		t.Fatalf("D vs C should be equivocation, got %v", err)
	}
	// equivocation with the SAME digest but different sizes: the size is
	// part of the content identity, not only the digest
	sameDigest := mk("f.txt", 5, "node-a", "3", 4)
	if _, err := Compare(C, sameDigest); !errors.Is(err, ErrEquivocation) {
		t.Fatalf("same-digest different-size should be equivocation, got %v", err)
	}
	// the message carries the full evidence: writer, version, both sides
	_, err := Compare(C, D)
	if err == nil || !strings.Contains(err.Error(), "node-a") || !strings.Contains(err.Error(), C.SHA256[:8]) || !strings.Contains(err.Error(), D.SHA256[:8]) {
		t.Fatalf("equivocation message lacks evidence: %v", err)
	}
	// an identical record is the same record: 0, no new version
	if got, err := Compare(C, C); err != nil || got != 0 {
		t.Fatalf("identical record: %d, %v", got, err)
	}
}

// Every claim is validated before any comparison.
func TestCompareValidatesClaims(t *testing.T) {
	good := mk("f.txt", 1, "node-a", "a", 3)
	// Both records carry the SAME mutation, so nothing else can be what
	// rejects them: a bad name alone would fail the same-name check, a
	// bad digest alone would look like equivocation.
	cases := map[string]func(Versioned) Versioned{
		"bad name":      func(r Versioned) Versioned { r.Name = "bad/name"; return r },
		"zero version":  func(r Versioned) Versioned { r.Version = 0; return r },
		"bad writer":    func(r Versioned) Versioned { r.WriterID = "node a!"; return r },
		"bad digest":    func(r Versioned) Versioned { r.SHA256 = "nothex"; return r },
		"negative size": func(r Versioned) Versioned { r.Size = -1; return r },
		"oversize":      func(r Versioned) Versioned { r.Size = MaxRecordBytes + 1; return r },
	}
	for name, mutate := range cases {
		bad := mutate(good)
		if _, err := Compare(bad, bad); err == nil {
			t.Fatalf("%s accepted when both records carry it", name)
		}
	}
	// single-sided cases where ONLY validation can reject: a zero
	// version or a bad writer on one side would otherwise compare as a
	// legitimate winner
	if _, err := Compare(good, mk("f.txt", 0, "node-a", "a", 3)); err == nil {
		t.Fatal("zero version on one side accepted as a winner")
	}
	if c, err := Compare(good, mk("f.txt", 1, "node-a", "a", 3)); err != nil || c != 0 {
		t.Fatalf("sanity: identical records should compare to 0: %d %v", c, err)
	}
	if _, err := Compare(mk("f.txt", 1, "node a!", "a", 3), good); err == nil {
		t.Fatal("bad writer on one side accepted")
	}
	// different logical names are not comparable
	x := good
	x.Name = "g.txt"
	if _, err := Compare(good, x); err == nil {
		t.Fatal("different names compared")
	}
}

// The plan is deterministic across arrival orders and directions, omits
// local winners and identical copies, includes names we do not hold, and
// never mutates its inputs.
func TestPlanDeterministicAcrossOrders(t *testing.T) {
	local := []Versioned{
		mk("a.txt", 1, "node-a", "1", 3), // remote wins
		mk("b.txt", 3, "node-z", "2", 4), // local wins
		mk("c.txt", 2, "node-a", "3", 5), // identical on both sides
	}
	remote := []Versioned{
		mk("b.txt", 1, "node-b", "4", 4),
		mk("a.txt", 2, "node-b", "5", 3),
		mk("c.txt", 2, "node-a", "3", 5),
		mk("d.txt", 1, "node-c", "6", 7), // only remote has it
	}
	want := []string{"a.txt", "d.txt"}

	plan, err := Plan(local, remote)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 2 || plan[0].Name != want[0] || plan[1].Name != want[1] {
		t.Fatalf("plan = %+v, want %v", plan, want)
	}
	if plan[0].Version != 2 || plan[1].WriterID != "node-c" {
		t.Fatalf("plan carries the wrong records: %+v", plan)
	}
	// the same inputs in every order produce the same plan
	orders := [][]Versioned{
		{remote[3], remote[0], remote[1], remote[2]},
		{remote[2], remote[3], remote[1], remote[0]},
		{remote[1], remote[2], remote[0], remote[3]},
	}
	for i, shuffled := range orders {
		p, err := Plan(local, shuffled)
		if err != nil {
			t.Fatal(err)
		}
		if len(p) != 2 || p[0].Name != want[0] || p[1].Name != want[1] {
			t.Fatalf("order %d changed the plan: %+v", i, p)
		}
	}
	// inputs not mutated
	if local[0].Version != 1 || remote[0].Version != 1 {
		t.Fatal("plan mutated its inputs")
	}
}

// Duplicate names on either side, and equivocation across sides, are
// errors — never silently tie-broken.
func TestPlanRejectsBadInput(t *testing.T) {
	a := mk("a.txt", 1, "node-a", "1", 3)
	b := mk("a.txt", 2, "node-b", "2", 3)
	if _, err := Plan(nil, []Versioned{a, b}); err == nil {
		t.Fatal("duplicate remote names accepted")
	}
	if _, err := Plan([]Versioned{a, b}, nil); err == nil {
		t.Fatal("duplicate local names accepted")
	}
	// equal writer/version with different content across the sides: the
	// NAME is quarantined, not the whole plan — other names keep syncing,
	// and the pair is returned as evidence
	conflicting := mk("a.txt", 1, "node-a", "9", 4)
	good := mk("z.txt", 1, "node-b", "8", 4)
	plan, conflicts, err := PlanWithConflicts([]Versioned{a}, []Versioned{conflicting, good})
	if err != nil {
		t.Fatalf("cross-side equivocation failed the whole plan: %v", err)
	}
	if len(plan) != 1 || plan[0].Name != "z.txt" {
		t.Fatalf("other names not planned: %+v", plan)
	}
	if len(conflicts) != 1 || conflicts[0].Local != a || conflicts[0].Remote != conflicting {
		t.Fatalf("equivocation evidence missing: %+v", conflicts)
	}
	// and the quarantined name is neither fetched nor overwritten
	if p, err := Plan([]Versioned{a}, []Versioned{conflicting}); err != nil || len(p) != 0 {
		t.Fatalf("quarantined name in the plan: %v %+v", err, p)
	}
	// an invalid record anywhere fails the whole plan
	bad := mk("a.txt", 1, "node-a", "1", 3)
	bad.WriterID = "bad id"
	if _, err := Plan(nil, []Versioned{bad}); err == nil {
		t.Fatal("invalid remote record accepted")
	}
	if _, err := Plan([]Versioned{bad}, nil); err == nil {
		t.Fatal("invalid local record accepted")
	}
}

// NextVersion: above every observed version, with the overflow guard.
func TestNextVersion(t *testing.T) {
	if v, err := NextVersion(); err != nil || v != 1 {
		t.Fatalf("empty: %d %v", v, err)
	}
	if v, err := NextVersion(3, 9, 5); err != nil || v != 10 {
		t.Fatalf("above all observed: %d %v", v, err)
	}
	if v, err := NextVersion(^uint64(0)); err == nil || v != 0 {
		t.Fatalf("overflow accepted: %d %v", v, err)
	}
}

// Both merge directions converge: applying Plan(A,B) to A and Plan(B,A)
// to B leaves equal maps, whatever order the records arrived in — and
// several peers merging in different orders end in the same state.
func TestBothMergeDirectionsConverge(t *testing.T) {
	apply := func(state map[string]Versioned, winners []Versioned) {
		for _, w := range winners {
			state[w.Name] = w
		}
	}
	A := map[string]Versioned{
		"f.txt": mk("f.txt", 3, "node-a", "1", 3),
		"g.txt": mk("g.txt", 5, "node-a", "2", 4),
	}
	B := map[string]Versioned{
		"f.txt": mk("f.txt", 4, "node-b", "3", 3),
		"g.txt": mk("g.txt", 5, "node-z", "4", 4),
		"h.txt": mk("h.txt", 1, "node-b", "5", 6),
	}
	planAB, err := Plan(mapValues(A), mapValues(B))
	if err != nil {
		t.Fatal(err)
	}
	apply(A, planAB)
	planBA, err := Plan(mapValues(B), mapValues(A))
	if err != nil {
		t.Fatal(err)
	}
	apply(B, planBA)
	if len(A) != len(B) {
		t.Fatalf("states diverged: %d vs %d names", len(A), len(B))
	}
	for name, a := range A {
		if b, ok := B[name]; !ok || a != b {
			t.Fatalf("states diverged at %s: %+v vs %+v", name, a, b)
		}
	}

	// three peers, merged in different orders, end in the same state
	P1 := []Versioned{mk("f.txt", 2, "node-a", "1", 3), mk("k.txt", 1, "node-a", "6", 2)}
	P2 := []Versioned{mk("f.txt", 3, "node-b", "2", 3), mk("k.txt", 1, "node-b", "7", 2)}
	P3 := []Versioned{mk("f.txt", 3, "node-c", "3", 3), mk("m.txt", 1, "node-c", "8", 1)}
	merge := func(order ...[]Versioned) map[string]Versioned {
		state := map[string]Versioned{}
		for _, peer := range order {
			if len(state) == 0 {
				for _, r := range peer {
					state[r.Name] = r
				}
				continue
			}
			winners, err := Plan(mapValues(state), peer)
			if err != nil {
				t.Fatal(err)
			}
			for _, w := range winners {
				state[w.Name] = w
			}
		}
		return state
	}
	s1 := merge(P1, P2, P3)
	s2 := merge(P3, P2, P1)
	s3 := merge(P2, P3, P1)
	for name, r := range s1 {
		if s2[name] != r || s3[name] != r {
			t.Fatalf("merge order changed the outcome at %s", name)
		}
	}
	if len(s1) != len(s2) || len(s1) != len(s3) {
		t.Fatal("merge orders produced different name sets")
	}
}

func mapValues(m map[string]Versioned) []Versioned {
	out := make([]Versioned, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}

// The bounds: over-size records and over-count catalogues are rejected
// before any comparison.
func TestSyncBounds(t *testing.T) {
	big := mk("f.txt", 1, "node-a", "1", MaxRecordBytes+1)
	if _, err := Compare(big, big); err == nil {
		t.Fatal("over-size record accepted")
	}
	many := make([]Versioned, MaxRecords+1)
	for i := range many {
		many[i] = mk("f.txt", 1, "node-a", "1", 3)
		many[i].Name = fmt.Sprintf("f%04d.txt", i)
	}
	if _, err := Plan(many, nil); err == nil {
		t.Fatal("over-count local catalogue accepted")
	}
	if _, err := Plan(nil, many); err == nil {
		t.Fatal("over-count remote catalogue accepted")
	}
}
