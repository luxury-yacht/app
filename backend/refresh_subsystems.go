package backend

import "github.com/luxury-yacht/app/backend/refresh/system"

func copyRefreshSubsystems(subsystems map[string]*system.Subsystem) map[string]*system.Subsystem {
	if len(subsystems) == 0 {
		return make(map[string]*system.Subsystem)
	}
	copied := make(map[string]*system.Subsystem, len(subsystems))
	for id, subsystem := range subsystems {
		copied[id] = subsystem
	}
	return copied
}

func (a *RefreshCoordinator) getRefreshSubsystem(clusterID string) *system.Subsystem {
	if a == nil || clusterID == "" {
		return nil
	}
	return a.resourceProjection.sessions.currentRefresh(clusterID)
}

func (a *RefreshCoordinator) setRefreshSubsystem(clusterID string, subsystem *system.Subsystem) {
	if a == nil || clusterID == "" {
		return
	}
	a.resourceProjection.sessions.replaceRefresh(clusterID, subsystem)
	if a.attention != nil && subsystem != nil {
		a.attention.RegisterTarget(clusterID, subsystem.IgnoreTargets)
	}
}

// swapRefreshSubsystem stores next as clusterID's subsystem and stops the
// previous one. It is only suitable when no live aggregate route still points
// at previous; routed rebuilds must update that route before stopping it.
func (a *RefreshCoordinator) swapRefreshSubsystem(clusterID string, next *system.Subsystem) {
	if a == nil || clusterID == "" {
		return
	}
	previous := a.getRefreshSubsystem(clusterID)
	a.setRefreshSubsystem(clusterID, next)
	if previous == nil || previous == next {
		return
	}
	a.stopRefreshGeneration(clusterID, previous)
}

func (a *RefreshCoordinator) takeRefreshSubsystem(clusterID string) *system.Subsystem {
	if a == nil || clusterID == "" {
		return nil
	}
	subsystem := a.resourceProjection.sessions.replaceRefresh(clusterID, nil)
	if a.attention != nil && subsystem != nil {
		a.attention.UnregisterTarget(clusterID, subsystem.IgnoreTargets)
	}
	return subsystem
}

func (r *RefreshCoordinator) snapshotRefreshSubsystems() map[string]*system.Subsystem {
	if r == nil {
		return make(map[string]*system.Subsystem)
	}
	return r.resourceProjection.sessions.refreshSnapshot()
}

func (a *RefreshCoordinator) replaceRefreshSubsystems(next map[string]*system.Subsystem) map[string]*system.Subsystem {
	if a == nil {
		return make(map[string]*system.Subsystem)
	}
	previous := a.resourceProjection.sessions.replaceAllRefresh(next)
	if a.attention != nil {
		for clusterID, subsystem := range previous {
			if subsystem != nil {
				a.attention.UnregisterTarget(clusterID, subsystem.IgnoreTargets)
			}
		}
	}
	for clusterID, subsystem := range next {
		if a.attention != nil && subsystem != nil {
			a.attention.RegisterTarget(clusterID, subsystem.IgnoreTargets)
		}
	}
	return previous
}
