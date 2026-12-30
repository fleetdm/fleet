package main

import (
	"fmt"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHostSeed(t *testing.T) {
	a, b := hostSeed{seed: 42, index: 7}, hostSeed{seed: 42, index: 7}
	require.Equal(t, a.uuid("host-uuid"), b.uuid("host-uuid"))
	require.Equal(t, a.str("serial", serialCharset, 12), b.str("serial", serialCharset, 12))
	require.InDelta(t, a.fraction("mdm"), b.fraction("mdm"), 0)

	_, err := uuid.Parse(a.uuid("host-uuid"))
	require.NoError(t, err)
	assert.NotEqual(t, a.uuid("host-uuid"), a.uuid("device-auth-token"))

	serial := a.str("serial", serialCharset, 12)
	require.Len(t, serial, 12)
	for _, c := range serial {
		require.Contains(t, serialCharset, string(c))
	}

	// Neighbouring hosts, and the same host index in another container, are different hosts.
	seen := map[string]struct{}{}
	for seed := int64(1); seed <= 20; seed++ {
		for index := 1; index <= 500; index++ {
			u := hostSeed{seed: seed, index: index}.uuid("host-uuid")
			_, dup := seen[u]
			require.False(t, dup, "duplicate UUID for seed %d index %d", seed, index)
			seen[u] = struct{}{}
		}
	}

	// These two shared a UUID when the generator kept only 31 bits of the hash.
	assert.NotEqual(t, hostSeed{seed: 42, index: 817}.uuid("host-uuid"), hostSeed{seed: 42, index: 25986}.uuid("host-uuid"))
}

func TestCachedStringStableForSeed(t *testing.T) {
	id := hostSeed{seed: 3, index: 11}
	first := (&agent{id: id, strings: map[string]string{}}).CachedString("hostname")
	again := (&agent{id: id, strings: map[string]string{}}).CachedString("hostname")
	require.Equal(t, first, again)
	other := (&agent{id: hostSeed{seed: 3, index: 12}, strings: map[string]string{}}).CachedString("hostname")
	assert.NotEqual(t, first, other)

	ios := (&mdmAgent{id: id, strings: map[string]string{}}).CachedString("hostname")
	require.Equal(t, ios, (&mdmAgent{id: id, strings: map[string]string{}}).CachedString("hostname"))
}

func TestSelectKernelsStableForSeed(t *testing.T) {
	kernels := make([]map[string]string, 10)
	for i := range kernels {
		kernels[i] = map[string]string{"version": fmt.Sprint(i)}
	}
	for index := 1; index <= 50; index++ {
		id := hostSeed{seed: 9, index: index}
		first := selectKernels(id.rng("kernels"), kernels)
		require.Equal(t, first, selectKernels(id.rng("kernels"), kernels))
	}
}
