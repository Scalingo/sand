//go:build integration

package integration

import (
	"bytes"
	"context"
	"net"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Scalingo/go-utils/errors/v3"
)

const (
	firstVMName  = "docker-1"
	secondVMName = "docker-2"
)

var cachedSSHConfig struct {
	sync.Mutex

	value string
}

type vm struct {
	name      string
	ip        string
	sshConfig string
}

func loadSSHConfig(t *testing.T) string {
	t.Helper()

	cachedSSHConfig.Lock()
	defer cachedSSHConfig.Unlock()
	if cachedSSHConfig.value != "" {
		return cachedSSHConfig.value
	}

	// Only discovery goes through Vagrant. Retry in case its machine index is busy.
	waitFor(t, "Vagrant SSH config", 15*time.Second, func(ctx context.Context) error {
		cmd := exec.CommandContext(ctx, "vagrant", "ssh-config", firstVMName, secondVMName)
		cmd.Dir = "../.."
		cmd.WaitDelay = time.Second
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		output, err := cmd.Output()
		if err != nil {
			return errors.Wrapf(ctx, err, "read Vagrant SSH config: %s", strings.TrimSpace(stderr.String()))
		}
		if len(bytes.TrimSpace(output)) == 0 {
			return errors.New(ctx, "read Vagrant SSH config: empty output")
		}
		cachedSSHConfig.value = string(output)
		return nil
	})
	return cachedSSHConfig.value
}

func (v vm) sandURL() string {
	return "http://" + net.JoinHostPort(v.ip, "9999")
}

func (v vm) runningServiceID(t *testing.T, composeFile, service string) string {
	t.Helper()

	id, err := v.docker(t.Context(), "compose", "--file", "/opt/sand/"+composeFile, "ps", "--quiet", service)
	require.NoError(t, err, "find Compose service %s on %s", service, v.name)
	require.NotEmpty(t, id, "expected a running %s container on %s", service, v.name)
	return id
}

func (v vm) docker(ctx context.Context, args ...string) (string, error) {
	return v.run(ctx, append([]string{"sudo", "-n", "docker"}, args...)...)
}

func (v vm) run(ctx context.Context, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()

	// SSH passes the command through the guest shell, not as separate arguments.
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
	}
	cmd := exec.CommandContext(ctx, "ssh", "-F", "/dev/stdin", "-T",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=5", "-o", "ServerAliveInterval=5",
		"-o", "ServerAliveCountMax=2", v.name, strings.Join(quoted, " "))
	cmd.Stdin = strings.NewReader(v.sshConfig)
	cmd.WaitDelay = time.Second

	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.Output()
	output := strings.TrimSpace(string(stdout))
	if err != nil {
		return "", errors.Wrapf(ctx, err, "run %s on %s: %s", strings.Join(args, " "), v.name,
			strings.TrimSpace(output+"\n"+stderr.String()))
	}
	return output, nil
}
