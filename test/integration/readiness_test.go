//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/Scalingo/go-utils/errors/v3"
)

const (
	etcd1ClientPort = "22379"
	etcd2ClientPort = "22381"
	etcd3ClientPort = "22383"
)

func waitForEtcd(t *testing.T, target vm) {
	t.Helper()

	waitFor(t, "etcd quorum from "+target.name, time.Minute, func(ctx context.Context) error {
		return probeEtcd(ctx, target, etcd1ClientPort, etcd2ClientPort, etcd3ClientPort)
	})
}

func probeEtcd(ctx context.Context, target vm, ports ...string) error {
	// etcd's /health checks quorum by default. These test endpoints use self-signed TLS.
	args := []string{"curl", "--insecure", "--noproxy", "*", "--fail-with-body",
		"--fail-early", "--silent", "--show-error", "--max-time", "5",
		"--write-out", "\n%{url_effective}: HTTP %{http_code}\n"}
	for _, port := range ports {
		args = append(args, "https://192.168.56.2:"+port+"/health")
	}
	_, err := target.run(ctx, args...)
	return err
}

func waitForSAND(t *testing.T, client *http.Client, target vm) {
	t.Helper()

	waitFor(t, "SAND on "+target.name, time.Minute, func(ctx context.Context) error {
		err := probeHTTP(ctx, client, http.MethodGet, target.sandURL()+"/networks", nil)
		if err != nil {
			return err
		}

		var manifest struct {
			Implements []string
		}
		url := "http://" + net.JoinHostPort(target.ip, "9998") + "/Plugin.Activate"
		err = probeHTTP(ctx, client, http.MethodPost, url, &manifest)
		if err != nil {
			return err
		}
		if !slices.Contains(manifest.Implements, "NetworkDriver") || !slices.Contains(manifest.Implements, "IpamDriver") {
			return errors.Errorf(ctx, "check Docker plugin manifest: got drivers %v", manifest.Implements)
		}
		return nil
	})
}

func probeHTTP(ctx context.Context, client *http.Client, method, url string, response any) error {
	req, err := http.NewRequestWithContext(ctx, method, url, nil)
	if err != nil {
		return errors.Wrap(ctx, err, "create readiness request")
	}
	res, err := client.Do(req)
	if err != nil {
		return errors.Wrap(ctx, err, "send readiness request")
	}
	defer res.Body.Close()

	if res.StatusCode != http.StatusOK {
		return errors.Errorf(ctx, "check %s %s: got HTTP %s", method, url, res.Status)
	}
	if response != nil {
		err = json.NewDecoder(res.Body).Decode(response)
		if err != nil {
			return errors.Wrap(ctx, err, "decode readiness response")
		}
	}
	return nil
}

func waitFor(t *testing.T, description string, timeout time.Duration, check func(context.Context) error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	err := waitUntil(ctx, check)
	if err != nil {
		t.Fatalf("wait for %s: %v", description, err)
	}
}

func waitUntil(ctx context.Context, check func(context.Context) error) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()

	for {
		err := check(ctx)
		if err == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return errors.Wrapf(ctx, err, "retry check: %v", ctx.Err())
		case <-ticker.C:
		}
	}
}
