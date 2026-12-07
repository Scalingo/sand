//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Scalingo/go-utils/errors/v3"
)

type etcdMember struct {
	service     string
	port        string
	containerID string
}

// TestAddEndpointAfterEtcdDisruption verifies that after three confirmed leader
// changes and, separately, a five-second outage of all three etcd members, a new
// endpoint with a fresh IP can ping an existing peer in both directions on the
// same overlay without restarting SAND.
func TestAddEndpointAfterEtcdDisruption(t *testing.T) {
	env := prepareOverlayTest(t)
	members := []etcdMember{
		{service: "etcd-1", port: etcd1ClientPort},
		{service: "etcd-2", port: etcd2ClientPort},
		{service: "etcd-3", port: etcd3ClientPort},
	}
	memberIDs := make([]string, len(members))
	for i := range members {
		members[i].containerID = env.first.runningServiceID(t, "docker-compose-vm1-etcd-cluster.yml", members[i].service)
		memberIDs[i] = members[i].containerID
	}

	overlay := env.createOverlay(t, "10.240.16.0/24")
	first := overlay.startContainer(t, env.first)
	second := overlay.startContainer(t, env.second)
	requirePing(t, first, second)
	requirePing(t, second, first)

	t.Run("Add endpoint after three leader changes", func(t *testing.T) {
		restoreEtcdOnCleanup(t, env, memberIDs)

		for i := 1; i <= 3; i++ {
			leader := waitForEtcdLeader(t, env, members)
			t.Logf("Stop etcd leader %s", leader.service)
			_, err := env.first.docker(t.Context(), "stop", leader.containerID)
			require.NoError(t, err, "stop etcd leader %s", leader.service)

			var survivors []etcdMember
			for _, member := range members {
				if member != leader {
					survivors = append(survivors, member)
				}
			}
			successor := waitForEtcdLeader(t, env, survivors)
			t.Logf("Leader change %d: %s to %s", i, leader.service, successor.service)
			startEtcdMembers(t, env, leader.containerID)
		}

		joined := overlay.startContainer(t, env.second, "--ip", "10.240.16.100")
		require.Equal(t, "10.240.16.100", joined.ip.String())
		requirePing(t, first, joined)
		requirePing(t, joined, first)
	})

	t.Run("Add endpoint after a full cluster outage", func(t *testing.T) {
		const outageDuration = 5 * time.Second
		restoreEtcdOnCleanup(t, env, memberIDs)

		t.Logf("Stop all etcd members for %s", outageDuration)
		_, err := env.first.docker(t.Context(), append([]string{"stop"}, memberIDs...)...)
		require.NoError(t, err, "stop all etcd members")
		running, err := env.first.docker(t.Context(),
			append([]string{"inspect", "--format", "{{.State.Running}}"}, memberIDs...)...)
		require.NoError(t, err, "inspect stopped etcd members")
		require.Equal(t, "false\nfalse\nfalse", running, "all etcd members must be stopped")
		time.Sleep(outageDuration)

		t.Log("Restart all etcd members")
		startEtcdMembers(t, env, memberIDs...)
		// Use a fresh IP so stale neighbor entries from the first join cannot mask a failure.
		joined := overlay.startContainer(t, env.second, "--ip", "10.240.16.101")
		require.Equal(t, "10.240.16.101", joined.ip.String())
		requirePing(t, first, joined)
		requirePing(t, joined, first)
	})
}

func waitForEtcdLeader(t *testing.T, env overlayTestEnv, candidates []etcdMember) etcdMember {
	t.Helper()

	var leader etcdMember
	waitFor(t, "an etcd leader among the running members", time.Minute, func(ctx context.Context) error {
		for _, member := range candidates {
			statusURL := "https://" + env.first.ip + ":" + member.port + "/v3/maintenance/status"
			output, err := env.second.run(ctx, "curl", "--insecure", "--noproxy", "*",
				"--fail-with-body", "--silent", "--show-error", "--max-time", "5", "--json", "{}", statusURL)
			if err != nil {
				return err
			}

			var status struct {
				Header struct {
					MemberID string `json:"member_id"`
				} `json:"header"`
				Leader string `json:"leader"`
			}
			err = json.Unmarshal([]byte(output), &status)
			if err != nil {
				return errors.Wrapf(ctx, err, "decode etcd status from %s", member.service)
			}
			if status.Leader != "" && status.Leader != "0" && status.Leader == status.Header.MemberID {
				leader = member
				return nil
			}
		}
		return errors.New(ctx, "no running etcd member reports itself as leader")
	})
	return leader
}

func startEtcdMembers(t *testing.T, env overlayTestEnv, memberIDs ...string) {
	t.Helper()

	_, err := env.first.docker(t.Context(), append([]string{"start"}, memberIDs...)...)
	require.NoError(t, err, "start etcd members")
	waitForEtcd(t, env.second)
}

func restoreEtcdOnCleanup(t *testing.T, env overlayTestEnv, memberIDs []string) {
	t.Helper()

	registerCleanup(t, "restore all etcd members", func(ctx context.Context) error {
		_, err := env.first.docker(ctx, append([]string{"start"}, memberIDs...)...)
		if err != nil {
			return err
		}
		return waitUntil(ctx, func(ctx context.Context) error {
			return probeEtcd(ctx, env.second, etcd1ClientPort, etcd2ClientPort, etcd3ClientPort)
		})
	})
}
