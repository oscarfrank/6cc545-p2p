package syncstate

import (
	"errors"
	"fmt"
	"sort"
)

// Equivocation records one quarantined pair: the local and remote
// records that share a writer and version but disagree on content.
// Neither side can win, so the name is skipped and the evidence is
// carried for the caller to report.
type Equivocation struct {
	Local  Versioned
	Remote Versioned
}

// PlanWithConflicts is Plan with the quarantined pairs as evidence: the
// winners for every name that can be decided, plus each equivocating
// local/remote pair. One bad name cannot stop the other names from
// syncing; the quarantined name is simply neither fetched nor overwritten,
// on either side, until a newer version of it is written.
func PlanWithConflicts(local, remote []Versioned) ([]Versioned, []Equivocation, error) {
	if len(local) > MaxRecords || len(remote) > MaxRecords {
		return nil, nil, fmt.Errorf("catalogue exchange exceeds %d records", MaxRecords)
	}
	localByName := make(map[string]Versioned, len(local))
	for _, r := range local {
		if err := r.Validate(); err != nil {
			return nil, nil, err
		}
		if _, dup := localByName[r.Name]; dup {
			return nil, nil, fmt.Errorf("duplicate local name %q", r.Name)
		}
		localByName[r.Name] = r
	}
	remoteByName := make(map[string]Versioned, len(remote))
	for _, r := range remote {
		if err := r.Validate(); err != nil {
			return nil, nil, err
		}
		if _, dup := remoteByName[r.Name]; dup {
			return nil, nil, fmt.Errorf("duplicate remote name %q", r.Name)
		}
		remoteByName[r.Name] = r
	}
	var plan []Versioned
	var conflicts []Equivocation
	for name, rem := range remoteByName {
		loc, have := localByName[name]
		if have {
			c, err := Compare(loc, rem)
			if err != nil {
				if !errors.Is(err, ErrEquivocation) {
					return nil, nil, err
				}
				// Quarantined: neither record can win, so the name is
				// neither fetched nor overwritten. The other names keep
				// syncing; the pair is returned as evidence.
				conflicts = append(conflicts, Equivocation{Local: loc, Remote: rem})
				continue
			}
			if c >= 0 {
				// the local record wins or is identical: nothing to fetch
				continue
			}
		}
		// no local record, or the remote record wins
		plan = append(plan, rem)
	}
	sort.Slice(plan, func(i, j int) bool { return plan[i].Name < plan[j].Name })
	sort.Slice(conflicts, func(i, j int) bool { return conflicts[i].Local.Name < conflicts[j].Local.Name })
	return plan, conflicts, nil
}

// Plan returns remote winners sorted by name without mutating either input.
// An identical remote version is omitted. Duplicate logical names are
// invalid. The plan is detached and deterministic — the same local and
// remote records produce the same plan whatever the arrival order — and it
// performs no I/O and installs no metadata: a name in the plan means
// "download this winner", never "the content is already here". Plan
// DISCARDS the quarantined equivocating pairs without reporting them:
// callers that need to report a quarantine — the sync loop will log
// every pair (Task 10.6) — must use PlanWithConflicts, which returns the
// same plan plus the evidence.
func Plan(local, remote []Versioned) ([]Versioned, error) {
	p, _, err := PlanWithConflicts(local, remote)
	return p, err
}
