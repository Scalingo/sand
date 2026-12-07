# Vagrant integration tests

## Run the suite

Install Go, Vagrant, VirtualBox, and an OpenSSH client. Run these commands from
the repository root on the host, not inside the Compose `test` container:

```sh
./test/integration/setup.sh
go test -tags=integration -count=1 -v ./test/integration
```

`setup.sh` boots and provisions both VMs, then starts the matching Compose stack:

- `docker-1`: `docker-compose-vm1-etcd-cluster.yml`
- `docker-2`: `docker-compose-vm2-etcd-cluster.yml`

## Reruns and cleanup

- Each test removes its own containers and networks.
- The suite reads Vagrant's SSH settings once, then uses SSH directly to avoid
  reacquiring Vagrant's machine locks.
- Rerun `go test` without restarting the VMs.
- Use dedicated test VMs and run only one copy of the suite at a time: the suite
  restarts one SAND agent and temporarily stops the etcd cluster.
- The VMs stay running for debugging. To stop them and keep their data, run
  `vagrant halt docker-1 docker-2`.

## Check etcd manually

For a one-off check with `etcdctl`, run this from `/opt/sand` on `docker-1`:

```sh
sudo docker compose -f docker-compose-vm1-etcd-cluster.yml run --rm etcdctl3
```
