# Agent instructions

Read [the design](docs/design.md) and [CONTRIBUTING.md](CONTRIBUTING.md) before
changing code.

- Use only the public API of ceph-testcontainers-go, and only from
  `internal/fixture`.
- Never treat a closed socket, a PID or a Docker label as proof that a cluster
  is gone or may be deleted.
- Keep keys out of arguments, records, logs, errors and command output.
- Keep the tree to code and the documents that explain it. Put results, attempts
  and plans in the issue or pull request.
- Write repository content in English. Keep host names, local paths, accounts
  and secrets out of it.
- Stage files by path. Merge the base branch instead of rebasing, and never
  force-push.
