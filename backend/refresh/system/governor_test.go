package system

import (
	"reflect"
	"testing"
)

func TestGovernorPolicyAssign(t *testing.T) {
	cases := []struct {
		name            string
		keepLive        int
		mru             []string
		visible         map[string]bool
		pausedForMemory map[string]bool
		want            map[string]ResourceTier
	}{
		{
			name: "single visible cluster is foreground",
			mru:  []string{"a"}, visible: map[string]bool{"a": true}, keepLive: 3,
			want: map[string]ResourceTier{"a": TierForeground},
		},
		{
			name: "the count includes the cluster in view, rest cold",
			mru:  []string{"a", "b", "c", "d"}, visible: map[string]bool{"a": true}, keepLive: 3,
			want: map[string]ResourceTier{"a": TierForeground, "b": TierBackground, "c": TierBackground, "d": TierCold},
		},
		{
			name: "a cluster in view takes its place wherever it is in the order",
			mru:  []string{"b", "a", "c"}, visible: map[string]bool{"a": true}, keepLive: 2,
			want: map[string]ResourceTier{"b": TierBackground, "a": TierForeground, "c": TierCold},
		},
		{
			name: "a second window takes a place, it does not add one",
			mru:  []string{"a", "b", "c", "d"}, visible: map[string]bool{"a": true, "b": true}, keepLive: 3,
			want: map[string]ResourceTier{"a": TierForeground, "b": TierForeground, "c": TierBackground, "d": TierCold},
		},
		{
			name: "clusters in view stay live beyond the count",
			mru:  []string{"a", "b", "c"}, visible: map[string]bool{"a": true, "c": true}, keepLive: 1,
			want: map[string]ResourceTier{"a": TierForeground, "b": TierCold, "c": TierForeground},
		},
		{
			name: "with none in view, as on Global, the latest ones fill the count",
			mru:  []string{"a", "b", "c", "d"}, visible: nil, keepLive: 3,
			want: map[string]ResourceTier{"a": TierBackground, "b": TierBackground, "c": TierBackground, "d": TierCold},
		},
		{
			name: "a cluster paused for memory keeps its place, so no older one takes it",
			mru:  []string{"a", "b", "c", "d"}, visible: map[string]bool{"a": true}, keepLive: 3, pausedForMemory: map[string]bool{"c": true},
			want: map[string]ResourceTier{"a": TierForeground, "b": TierBackground, "c": TierCold, "d": TierCold},
		},
		{
			name: "zero leaves only the clusters in view",
			mru:  []string{"a", "b", "c"}, visible: map[string]bool{"a": true}, keepLive: 0,
			want: map[string]ResourceTier{"a": TierForeground, "b": TierCold, "c": TierCold},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := GovernorPolicy{KeepLive: c.keepLive}.Assign(c.mru, c.visible, c.pausedForMemory)
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("Assign(%v, %v, paused=%v) =\n  %v\nwant\n  %v", c.mru, c.visible, c.pausedForMemory, got, c.want)
			}
		})
	}
}

func TestPlanGovernorTransitions(t *testing.T) {
	// indexByCluster lets assertions ignore the (nondeterministic) map-iteration
	// order PlanGovernorTransitions inherits from its `desired` input.
	indexByCluster := func(ts []GovernorTransition) map[string]GovernorTransition {
		out := make(map[string]GovernorTransition, len(ts))
		for _, t := range ts {
			out[t.ClusterID] = t
		}
		return out
	}

	cases := []struct {
		name        string
		lastApplied map[string]ResourceTier
		desired     map[string]ResourceTier
		want        map[string]GovernorTransition
	}{
		{
			name:        "cold start: foreground and background built, cold torn down",
			lastApplied: nil,
			desired:     map[string]ResourceTier{"a": TierForeground, "b": TierBackground, "c": TierCold},
			want: map[string]GovernorTransition{
				"a": {ClusterID: "a", Tier: TierForeground, EnsureRunning: true},
				"b": {ClusterID: "b", Tier: TierBackground, EnsureRunning: true},
				"c": {ClusterID: "c", Tier: TierCold, Teardown: true},
			},
		},
		{
			name:        "no-op when tier is unchanged",
			lastApplied: map[string]ResourceTier{"a": TierForeground, "b": TierBackground},
			desired:     map[string]ResourceTier{"a": TierForeground, "b": TierBackground},
			want:        map[string]GovernorTransition{},
		},
		{
			name:        "promote background->foreground keeps subsystem running",
			lastApplied: map[string]ResourceTier{"a": TierBackground},
			desired:     map[string]ResourceTier{"a": TierForeground},
			want: map[string]GovernorTransition{
				"a": {ClusterID: "a", Tier: TierForeground, EnsureRunning: true},
			},
		},
		{
			name:        "demote foreground->background keeps subsystem running",
			lastApplied: map[string]ResourceTier{"a": TierForeground},
			desired:     map[string]ResourceTier{"a": TierBackground},
			want: map[string]GovernorTransition{
				"a": {ClusterID: "a", Tier: TierBackground, EnsureRunning: true},
			},
		},
		{
			name:        "demote background->cold tears down",
			lastApplied: map[string]ResourceTier{"a": TierBackground},
			desired:     map[string]ResourceTier{"a": TierCold},
			want: map[string]GovernorTransition{
				"a": {ClusterID: "a", Tier: TierCold, Teardown: true},
			},
		},
		{
			name:        "re-warm cold->foreground rebuilds",
			lastApplied: map[string]ResourceTier{"a": TierCold},
			desired:     map[string]ResourceTier{"a": TierForeground},
			want: map[string]GovernorTransition{
				"a": {ClusterID: "a", Tier: TierForeground, EnsureRunning: true},
			},
		},
		{
			name:        "cluster dropped from desired (closed) produces no transition",
			lastApplied: map[string]ResourceTier{"a": TierForeground, "b": TierBackground},
			desired:     map[string]ResourceTier{"a": TierForeground},
			want:        map[string]GovernorTransition{},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := indexByCluster(PlanGovernorTransitions(c.lastApplied, c.desired))
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("PlanGovernorTransitions(%v, %v) =\n  %v\nwant\n  %v", c.lastApplied, c.desired, got, c.want)
			}
		})
	}
}

func TestResourceTierString(t *testing.T) {
	for tier, want := range map[ResourceTier]string{TierForeground: "foreground", TierBackground: "background", TierCold: "cold"} {
		if tier.String() != want {
			t.Fatalf("%d.String() = %q, want %q", tier, tier.String(), want)
		}
	}
}
