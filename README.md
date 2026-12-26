# ceph-testcontainers-cli

`ceph-testcontainers` prepares disposable Ceph clusters in Docker for tests in
any language. A cluster keeps running after the command and the terminal that
started it are gone. Any later command finds it by name.

The clusters come from
[ceph-testcontainers-go](https://github.com/JSYoo5B/ceph-testcontainers-go).
Go tests can use that library directly.

## Requirements

- Linux or macOS
- Docker, as Testcontainers finds it: `tc.host` in
  `~/.testcontainers.properties`, `DOCKER_HOST` or the local socket. The Docker
  CLI context is not used.

## Install

There are no binary releases yet. Build the program with Go 1.26 or later.

```sh
go install github.com/JSYoo5B/ceph-testcontainers-cli/cmd/ceph-testcontainers@latest
```

## Use

```sh
# Start a cluster. The command returns when clients can do I/O.
ceph-testcontainers up dev -f cluster.yaml --image quay.io/ceph/ceph:v20.2.6

# From any other terminal or process:
ceph-testcontainers list
ceph-testcontainers status dev
ceph-testcontainers client create dev app --mon 'allow r' --osd 'allow rw pool=data'
ceph-testcontainers connection dev --client app --output-dir ./dev-ceph

ceph-testcontainers down dev
```

`list`, `status`, `up` and `connection` accept `--json`. The output never contains
keys. A command that fails exits with 1.

### Cluster file

The file is a Cluster document of ceph-testcontainers-go. Its
[configuration reference](https://github.com/JSYoo5B/ceph-testcontainers-go/blob/v1.4.0/config/README.md)
lists every field. References to Go values (`Ref`, `TLS` and `Customizers`)
cannot be used here.

```yaml
cephtestcontainers: v1
Cluster:
  OSDCount: 3
  Pools:
    - Name: data
      Application: rados
```

Without a file, `up` starts one monitor, one manager and two OSDs.

### Connect a client

A Ceph client connects to every daemon, so it must run where it can reach their
addresses.

| Client | Start the cluster with | Connect |
| --- | --- | --- |
| A container | the default network | Join the network that `status` shows and mount the files. |
| A process on the Docker host | `--host-network` | Use the files directly. |

`ceph.conf` names the keyring by its path. When a container mounts the files
elsewhere, say so with `--mount-dir`:

```sh
ceph-testcontainers connection dev --client app --output-dir ./dev-ceph --mount-dir /etc/ceph
docker run --rm --network "$(ceph-testcontainers status dev --json | jq -r .network.name)" \
  -v "$PWD/dev-ceph:/etc/ceph:ro" quay.io/ceph/ceph:v20.2.6 rados --id app -p data ls
```

The keyring is a credential. The files belong to you, and `down` does not delete
them. `client.admin` is available only with an explicit `--admin`.

### When something goes wrong

| Phase in `status` | Meaning | What to do |
| --- | --- | --- |
| `failed` | The start failed and its resources were removed. | Read the error, then run `up` again. |
| `cleanup-pending` | Some resources could not be removed. | Fix the cause, then repeat `down`. |
| `lost` | The controller process died, and Ryuk removes the resources. | Run `down`, which waits until they are gone. |
| `unreachable` | The controller process does not answer. | Look at its log. Nothing is removed. |

A cluster does not survive the death of its controller, a restart of Docker or a
reboot. State and logs are in `~/.ceph-testcontainers`, or in
`$CEPH_TESTCONTAINERS_HOME`.

[Design](docs/design.md) · [Contributing](CONTRIBUTING.md) · [MIT License](LICENSE)
