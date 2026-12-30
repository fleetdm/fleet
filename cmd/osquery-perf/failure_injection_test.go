package main

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testHostUUIDs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = uuid.NewString()
	}
	return out
}

func TestStableFraction(t *testing.T) {
	for _, u := range testHostUUIDs(100) {
		v := stableFraction(u, "k")
		require.GreaterOrEqual(t, v, 0.0)
		require.Less(t, v, 1.0)
		require.InDelta(t, v, stableFraction(u, "k"), 0)
	}
	u := uuid.NewString()
	assert.NotEqual(t, stableFraction(u, "a"), stableFraction(u, "b"))
}

func TestInstallPermafailCohort(t *testing.T) {
	hosts := testHostUUIDs(20000)
	for _, prob := range []float64{0, 0.05, 0.5, 1} {
		n := 0
		for _, u := range hosts {
			if inInstallPermafailCohort(u, prob) {
				n++
			}
		}
		assert.InDelta(t, prob, float64(n)/float64(len(hosts)), 0.02, "prob %v", prob)
	}

	for _, u := range hosts[:100] {
		require.False(t, inInstallPermafailCohort(u, 0))
		require.True(t, inInstallPermafailCohort(u, 1))
		inCohort := inInstallPermafailCohort(u, 0.3)
		require.Equal(t, inCohort, inInstallPermafailCohort(u, 0.3))
	}
}

func TestRunPolicySticky(t *testing.T) {
	const policies = 20
	hosts := testHostUUIDs(2000)
	passes := 0
	for _, u := range hosts {
		a := &agent{UUID: u, policyPassProb: 0.3, stickyPolicies: true}
		for p := range policies {
			name := fmt.Sprintf("fleet_policy_query_%d", p)
			first := len(a.runPolicy(name, "SELECT 1 FROM os_version"))
			for range 5 {
				require.Len(t, a.runPolicy(name, "SELECT 1 FROM os_version"), first)
			}
			passes += first
		}
	}
	assert.InDelta(t, 0.3, float64(passes)/float64(len(hosts)*policies), 0.02)

	a := &agent{UUID: uuid.NewString(), policyPassProb: 0, stickyPolicies: true}
	assert.Len(t, a.runPolicy("fleet_policy_query_1", "select 1;"), 1)
	a.policyPassProb = 1
	assert.Empty(t, a.runPolicy("fleet_policy_query_1", "SELECT 0"))
}

func TestRunPolicyNotSticky(t *testing.T) {
	a := &agent{UUID: uuid.NewString(), policyPassProb: 0.5}
	seen := map[int]bool{}
	for range 200 {
		seen[len(a.runPolicy("fleet_policy_query_1", "SELECT 1 FROM os_version"))] = true
	}
	assert.Len(t, seen, 2, "without sticky results a host re-rolls on every report")
}

func TestScriptExitCode(t *testing.T) {
	const n = 20000
	for _, prob := range []float64{0, 0.2, 1} {
		a := &agent{scriptExecFailProb: prob}
		fails := 0
		for range n {
			fails += a.scriptExitCode()
		}
		assert.InDelta(t, prob, float64(fails)/n, 0.02, "prob %v", prob)
	}
}
