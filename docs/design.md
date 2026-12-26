# Design

## Problem

A test in any language needs a Ceph cluster that one command starts and other
commands use and remove. ceph-testcontainers-go keeps a cluster as Go handles in
one process. Those handles hold what a container ID cannot: which resources the
cluster owns, the keys of its clients and what is left after a partial cleanup.
Its resources also belong to a Testcontainers session, and Ryuk removes them
when the process of that session ends.

## One controller per cluster

`up` starts a detached controller process, and the controller itself starts the
cluster. It keeps the handles until the resources are gone. All other commands
are short requests to it.

```text
up dev ───────── starts ────────▶ controller (dev) ── ceph-testcontainers-go ──▶ Ceph
status dev ─────┐                      ▲
connection dev ─┼── Unix socket ───────┘
down dev ───────┘
```

- A central daemon would need installation and supervision, and its failure
  would affect every cluster.
- Rebuilding the handles from files in every command would need ownership
  recovery that the library does not offer.

The controller is the same binary with a hidden command. It runs in its own
session (`setsid`), so closing the terminal or interrupting `up` does not reach
it. SIGTERM makes it remove the cluster, like `down`.

## Names, liveness and identity

Every name has a lock file. `up` takes an exclusive `flock` and passes the open
file to the controller. The claim therefore has no gap between the two
processes, and the kernel releases it when the controller ends for any reason.
The lock alone decides whether a controller lives. A PID can be reused and is
stored only for people.

Every cluster has a random ID. A command reads it from the record and sends it
with each request, and the controller refuses any other ID. A request for an old
cluster can never act on a new one with the same name.

The record holds the name, ID, phase, Docker engine ID and Testcontainers
session. It is written before the first Docker resource exists. It never holds
credentials.

## Phases

```text
starting ──▶ ready ──▶ stopping ──▶ (removed)
    │                     │  ▲
    │                     ▼  │ down
    │              cleanup-pending
    └──▶ stopping ──▶ failed
```

`lost` and `unreachable` are conclusions of a reader and are never stored: the
lock is free, or it is held but nobody answers. The phase says nothing about
Ceph's health, which `status` reports separately.

- The controller bounds the start, not `up`. After an interrupted `up`, the
  cluster still becomes ready.
- A failed start removes its partial cluster before it is reported.
- `down` refuses while containers of others are on the cluster network, because
  the network could not be removed after the daemons are gone.
- A failed cleanup keeps the controller and its handles for the next `down`.

## Death of the controller

Ryuk removes the resources of a session shortly after its process is gone.
`down` on a lost cluster only watches that. It checks that it talks to the same
Docker engine and forgets the cluster once nothing carries the session label. It
never deletes by label, because a label does not prove ownership. What Ryuk
leaves is listed for the user.

Testcontainers derives the session from the parent process at startup. Each
controller has its own `up` as parent, so sessions, and the reach of Ryuk, are
separate. An orphaned controller would share a session with other orphans, so a
controller whose parent is already gone starts nothing.

Keeping a cluster across the death of its controller, a Docker restart or a
reboot is not supported. It would need ownership recovery in the library and a
different Ryuk policy.

## Credentials

- The state directory has mode 0700 and must belong to the user. This protects
  the socket, which hands out keys without further authentication.
- The cluster file reaches the controller through a pipe, because it can contain
  secrets. Keys never appear in arguments, records, logs or command output.
- `connection` gets `ceph.conf` and the keyring in one request and publishes both
  by one rename, so a reader never sees half a pair.
- Before the controller hands out a client's files, it compares the key with the
  one that Ceph holds. A failure is an error and never falls back to
  `client.admin`.

## Code

| Package | Responsibility |
| --- | --- |
| `cmd/ceph-testcontainers` | Entry point |
| `internal/cli` | Commands, output, launch of the controller, files for the user |
| `internal/state` | State directory, records and locks |
| `internal/control` | Protocol: JSON over HTTP on the Unix socket |
| `internal/controller` | Phases, admission of requests, removal and retry |
| `internal/fixture` | The only package that uses ceph-testcontainers-go and Docker |

`internal/controller` sees the cluster through an interface, so its phases are
tested without Docker. The cluster file is the library's own document. New
cluster settings belong there and not in a second format here.
