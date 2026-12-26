# Contributing

Read [the design](docs/design.md) before you change how processes, phases or
cleanup work, and update it together with the code.

## Checks

```sh
gofmt -l .
go vet ./...
go test -race ./...
go mod tidy -diff
```

The end-to-end test builds the program and runs every command as a separate
process against Docker. It runs only when an image is given. Three clusters run
at the same time.

```sh
CEPH_TESTCONTAINERS_E2E_IMAGE=quay.io/ceph/ceph:v20.2.6 go test -count=1 -v ./internal/e2e
```

Run it for every change to the controller, the state files or the fixture. Put
the result in the pull request with the host architecture and Docker version.

## References to Ceph

Describe a defect by its mechanism and the affected releases. Do not link
upstream pull requests, issues or trackers, because GitHub adds a back-reference
to them.
