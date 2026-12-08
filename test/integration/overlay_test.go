//go:build integration

package integration

import (
	"context"
	"net/http"
	"net/netip"
	"testing"
	"time"

	"github.com/gofrs/uuid/v5"
	"github.com/stretchr/testify/require"

	"github.com/Scalingo/sand/api/params"
	"github.com/Scalingo/sand/client/sand"
)

const busyboxImage = "busybox:1.37.0"

// TestPingAcrossVMs verifies that containers on the same overlay can ping across VMs.
func TestPingAcrossVMs(t *testing.T) {
	env := prepareOverlayTest(t)
	overlay := env.createOverlay(t, "")
	first := overlay.startContainer(t, env.first)
	second := overlay.startContainer(t, env.second)
	requirePing(t, second, first)
}

// TestIsolateOverlays verifies that containers can ping within each overlay,
// but not between overlays on distinct subnets, in either direction.
func TestIsolateOverlays(t *testing.T) {
	env := prepareOverlayTest(t)
	overlayA := env.createOverlay(t, "10.240.11.0/24")
	overlayB := env.createOverlay(t, "10.240.12.0/24")
	firstA := overlayA.startContainer(t, env.first)
	secondA := overlayA.startContainer(t, env.second)
	firstB := overlayB.startContainer(t, env.first)
	secondB := overlayB.startContainer(t, env.second)

	requirePing(t, firstA, secondA)
	requirePing(t, secondA, firstA)
	requirePing(t, firstB, secondB)
	requirePing(t, secondB, firstB)

	requireBlockedPing(t, firstA, secondB)
	requireBlockedPing(t, secondB, firstA)
	requireBlockedPing(t, firstB, secondA)
	requireBlockedPing(t, secondA, firstB)
}

// TestReplaceEndpoint verifies that after a reachable container is removed,
// a peer can reach its replacement at a new IP without restarting either agent,
// and the old IP no longer responds.
func TestReplaceEndpoint(t *testing.T) {
	env := prepareOverlayTest(t)
	overlay := env.createOverlay(t, "10.240.13.0/24")
	original := overlay.startContainer(t, env.first)
	peer := overlay.startContainer(t, env.second)
	requirePing(t, peer, original)

	err := original.remove(t.Context())
	require.NoError(t, err, "remove original endpoint")
	requireBlockedPing(t, peer, original)

	// A fresh IP makes the peer learn the new endpoint instead of reusing its old neighbor entry.
	replacementIP := netip.MustParseAddr("10.240.13.100")
	require.NotEqual(t, original.ip, replacementIP)
	replacement := overlay.startContainer(t, env.first, "--ip", replacementIP.String())
	require.Equal(t, replacementIP, replacement.ip, "replacement overlay IP")
	requirePing(t, peer, replacement)
	requireBlockedPing(t, peer, original)
}

// TestRestartOneAgent verifies that after restarting SAND on docker-2,
// existing containers can still communicate and a new container can join.
func TestRestartOneAgent(t *testing.T) {
	env := prepareOverlayTest(t)
	overlay := env.createOverlay(t, "10.240.14.0/24")
	first := overlay.startContainer(t, env.first)
	second := overlay.startContainer(t, env.second)
	requirePing(t, first, second)
	requirePing(t, second, first)

	t.Logf("Restart SAND on %s", env.second.name)
	agent := env.second.runningServiceID(t, "docker-compose-vm2-etcd-cluster.yml", "web")
	_, err := env.second.docker(t.Context(), "restart", agent)
	require.NoError(t, err, "restart SAND on %s", env.second.name)
	waitForSAND(t, env.httpClient, env.second)

	requirePing(t, first, second)
	requirePing(t, second, first)

	joined := overlay.startContainer(t, env.second)
	requirePing(t, first, joined)
	requirePing(t, joined, first)
}

type overlayTestEnv struct {
	first      vm
	second     vm
	httpClient *http.Client
	sandClient sand.Client
}

type testOverlay struct {
	name   string
	subnet netip.Prefix
}

type overlayContainer struct {
	vm vm
	id string
	ip netip.Addr
}

// prepareOverlayTest checks etcd quorum from docker-2 and waits for the SAND API
// and Docker plugin on both VMs before each test.
func prepareOverlayTest(t *testing.T) overlayTestEnv {
	t.Helper()

	sshConfig := loadSSHConfig(t)
	first := vm{name: firstVMName, ip: "192.168.56.2", sshConfig: sshConfig}
	second := vm{name: secondVMName, ip: "192.168.56.3", sshConfig: sshConfig}
	httpClient := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{}}
	t.Cleanup(httpClient.CloseIdleConnections)

	t.Log("Check etcd quorum and SAND readiness on both VMs")
	waitForEtcd(t, second)
	waitForSAND(t, httpClient, first)
	waitForSAND(t, httpClient, second)

	return overlayTestEnv{
		first:      first,
		second:     second,
		httpClient: httpClient,
		sandClient: sand.NewClient(sand.WithURL(first.sandURL()), sand.WithHttpClient(httpClient)),
	}
}

func (e overlayTestEnv) createOverlay(t *testing.T, cidr string) testOverlay {
	t.Helper()

	name := "sand-integration-" + uuid.Must(uuid.NewV4()).String()
	network, err := e.sandClient.NetworkCreate(t.Context(), params.NetworkCreate{Name: name, IPRange: cidr})
	require.NoError(t, err, "create SAND network")
	require.NotEmpty(t, network.ID)
	registerCleanup(t, "delete SAND network "+network.ID, func(ctx context.Context) error {
		return e.sandClient.NetworkDelete(ctx, network.ID)
	})
	if cidr != "" {
		require.Equal(t, cidr, network.IPRange)
	}
	subnet, err := netip.ParsePrefix(network.IPRange)
	require.NoError(t, err, "parse overlay subnet")

	createDockerNetwork(t, e.first, name, network.ID)
	createDockerNetwork(t, e.second, name, network.ID)

	return testOverlay{name: name, subnet: subnet}
}

func requirePing(t *testing.T, source, destination *overlayContainer) {
	t.Helper()

	t.Logf("Ping %s on %s from %s on %s", destination.ip, destination.vm.name, source.ip, source.vm.name)
	waitFor(t, "ping over the SAND overlay", 30*time.Second, func(ctx context.Context) error {
		_, err := source.vm.docker(ctx, "exec", source.id, "ping", "-c", "1", "-W", "2", destination.ip.String())
		return err
	})
}

func requireBlockedPing(t *testing.T, source, destination *overlayContainer) {
	t.Helper()

	t.Logf("Check that ping from %s on %s to %s on %s receives no reply", source.ip, source.vm.name, destination.ip, destination.vm.name)

	// Report ping's status separately so an SSH or Docker error cannot pass the check.
	status, err := source.vm.docker(t.Context(), "exec", source.id, "sh", "-c",
		`ping -c 1 -W 2 "$1" >&2; printf '%s\n' "$?"`, "sh", destination.ip.String())
	require.NoError(t, err, "run ping expected to receive no reply")
	require.Equal(t, "1", status, "expected no ping reply from %s to %s", source.ip, destination.ip)
}

func createDockerNetwork(t *testing.T, target vm, name, sandID string) {
	t.Helper()

	id, err := target.docker(t.Context(), "network", "create", "--driver", "sand", "--ipam-driver", "sand",
		"--opt", "sand-id="+sandID, "--ipam-opt", "sand-id="+sandID, name)
	require.NoError(t, err, "create Docker network on %s", target.name)
	registerCleanup(t, "remove Docker network on "+target.name, func(ctx context.Context) error {
		_, err := target.docker(ctx, "network", "rm", id)
		return err
	})
}

func (o testOverlay) startContainer(t *testing.T, target vm, options ...string) *overlayContainer {
	t.Helper()

	// Register cleanup before starting: Docker can leave a created container if the network driver rejects the start.
	name := o.name + "-" + target.name + "-" + uuid.Must(uuid.NewV4()).String()
	args := append([]string{"create", "--name", name, "--network", o.name}, options...)
	args = append(args, busyboxImage, "sleep", "300")
	id, err := target.docker(t.Context(), args...)
	require.NoError(t, err, "create container on %s", target.name)
	container := &overlayContainer{vm: target, id: id}
	registerCleanup(t, "remove container on "+target.name, container.remove)
	_, err = target.docker(t.Context(), "start", id)
	require.NoError(t, err, "start container on %s", target.name)

	address, err := target.docker(t.Context(), "inspect", "--format",
		`{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}`, id)
	require.NoError(t, err, "inspect container IP on %s", target.name)
	ip, err := netip.ParseAddr(address)
	require.NoError(t, err, "parse container overlay IP on %s", target.name)
	require.True(t, o.subnet.Contains(ip), "expected overlay IP %s to be in %s", ip, o.subnet)
	container.ip = ip
	return container
}

func (c *overlayContainer) remove(ctx context.Context) error {
	if c.id == "" {
		return nil
	}
	_, err := c.vm.docker(ctx, "rm", "--force", c.id)
	if err != nil {
		return err
	}
	c.id = ""
	return nil
}

func registerCleanup(t *testing.T, description string, action func(context.Context) error) {
	t.Helper()

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(t.Context()), 30*time.Second)
		defer cancel()
		err := action(ctx)
		if err != nil {
			t.Errorf("%s: %v", description, err)
		}
	})
}
