#!/usr/bin/env bash
set -euo pipefail

cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.."

vagrant up docker-1 docker-2
vagrant ssh docker-1 --no-tty -c 'cd /opt/sand && sudo docker compose -f docker-compose-vm1-etcd-cluster.yml up -d'
vagrant ssh docker-2 --no-tty -c 'cd /opt/sand && sudo docker compose -f docker-compose-vm2-etcd-cluster.yml up -d'
