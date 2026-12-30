package system

// ResourceTier is a cluster's runtime resource tier, assigned by the process-wide
// governor to bound RAM when many clusters are open (see
// docs/architecture/data-layer.md, "Lifecycle & governor").
//
//   - Foreground: the cluster the user is viewing — full ingestion.
//   - Background: recently-viewed, kept warm with reflectors live, up to a small
//     LRU budget so a tab-switch back is instant.
//
// Metrics demand is independent of governor tier and follows active frontend
// leases for each cluster.
//   - Cold: live producers stopped only after a retained serving baseline exists;
//     re-warmed (re-synced) when the user revisits.
type ResourceTier int

const (
	TierForeground ResourceTier = iota
	TierBackground
	TierCold
)

func (t ResourceTier) String() string {
	switch t {
	case TierForeground:
		return "foreground"
	case TierBackground:
		return "background"
	default:
		return "cold"
	}
}

// GovernorPolicy is the PURE tier-assignment policy. Keeping it a pure function of its
// inputs — independent of the subsystem build/teardown wiring — is what makes the
// memory policy unit-testable on its own; the wiring layer just applies the result.
type GovernorPolicy struct {
	// KeepLive is how many clusters stay live in all. Those in view come first and stay
	// live beyond it. The most recently viewed others fill what is left as Background, and
	// the rest go Cold.
	KeepLive int
}

// Assign returns the desired tier for each open cluster. `mru` lists the open clusters
// in most-recently-visible-first order; `visible` contains every cluster currently
// shown by at least one peer window (always Foreground if open). `pausedForMemory` contains
// the clusters that were paused to free memory. One still takes its place in the count:
// an older cluster would otherwise load in its place and use that memory again.
func (p GovernorPolicy) Assign(mru []string, visible, pausedForMemory map[string]bool) map[string]ResourceTier {
	out := make(map[string]ResourceTier, len(mru))
	taken := 0
	for _, id := range mru {
		if visible[id] {
			taken++
		}
	}
	for _, id := range mru {
		if visible[id] {
			out[id] = TierForeground
			continue
		}
		taken++
		if taken <= p.KeepLive && !pausedForMemory[id] {
			out[id] = TierBackground
		} else {
			out[id] = TierCold
		}
	}
	return out
}

// GovernorTransition is the action the wiring layer must take for one cluster to
// move it from its last-applied tier to its desired tier. Keeping the decision a
// PURE function of (lastApplied, desired) — separate from the subsystem build/
// teardown calls it triggers — is what makes the reconcile decisions unit-testable
// without standing up real refresh subsystems.
type GovernorTransition struct {
	ClusterID string
	Tier      ResourceTier
	// EnsureRunning is true when the cluster must be built+started if it is not
	// already (Foreground and Background both require a live subsystem).
	EnsureRunning bool
	// Teardown is true when the cluster must be torn down and its heap reclaimed
	// (Cold). When Teardown is true, EnsureRunning is false.
	Teardown bool
}

// PlanGovernorTransitions computes the per-cluster actions needed to move every
// open cluster from its last-applied tier to its desired tier. It returns one
// transition per cluster whose desired tier DIFFERS from last-applied (idempotent:
// clusters already at their desired tier produce no action). Clusters present in
// lastApplied but absent from desired are no longer open and are ignored — the
// open/close lifecycle (retireUnselectedClusters) owns their teardown, not the governor.
func PlanGovernorTransitions(lastApplied, desired map[string]ResourceTier) []GovernorTransition {
	var transitions []GovernorTransition
	for id, tier := range desired {
		if prev, ok := lastApplied[id]; ok && prev == tier {
			continue
		}
		t := GovernorTransition{ClusterID: id, Tier: tier}
		switch tier {
		case TierForeground:
			t.EnsureRunning = true
		case TierBackground:
			t.EnsureRunning = true
		default: // TierCold
			t.Teardown = true
		}
		transitions = append(transitions, t)
	}
	return transitions
}
