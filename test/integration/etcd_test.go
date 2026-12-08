//go:build integration

package integration

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// TestLoseOneEtcdMember verifies that after stopping etcd-1, the remaining two
// members maintain quorum and containers on a new overlay can ping across VMs.
// Cleanup restarts etcd-1 and waits for all three members to become healthy.
// This tests member loss, not VM loss: all three members run on docker-1.
func TestLoseOneEtcdMember(t *testing.T) {
	env := prepareOverlayTest(t)
	member := env.first.runningServiceID(t, "docker-compose-vm1-etcd-cluster.yml", "etcd-1")

	registerCleanup(t, "restore etcd-1 and verify all members are healthy", func(ctx context.Context) error {
		t.Log("Restart etcd-1 and check all three members")
		_, err := env.first.docker(ctx, "start", member)
		if err != nil {
			return err
		}
		return waitUntil(ctx, func(ctx context.Context) error {
			return probeEtcd(ctx, env.second, etcd1ClientPort, etcd2ClientPort, etcd3ClientPort)
		})
	})

	t.Log("Stop etcd-1 and check quorum with the two surviving members")
	_, err := env.first.docker(t.Context(), "stop", member)
	require.NoError(t, err, "stop etcd-1")
	waitFor(t, "etcd quorum without etcd-1", time.Minute, func(ctx context.Context) error {
		return probeEtcd(ctx, env.second, etcd2ClientPort, etcd3ClientPort)
	})

	overlay := env.createOverlay(t, "10.240.15.0/24")
	first := overlay.startContainer(t, env.first)
	second := overlay.startContainer(t, env.second)
	requirePing(t, first, second)
	requirePing(t, second, first)

	running, err := env.first.docker(t.Context(), "inspect", "--format", "{{.State.Running}}", member)
	require.NoError(t, err, "inspect etcd-1 after the overlay checks")
	require.Equal(t, "false", running, "etcd-1 must remain stopped throughout the test")
}
