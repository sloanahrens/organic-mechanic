# organic-mechanic

`om` — an editorial code reviewer. Point it at a branch or diff and it returns a
structured verdict: score, findings, approve/request_changes, exit code carrying the
result. Designed to gate a Gas Town refinery via a formula overlay, so request_changes
rides the existing send-back loop; equally usable standalone or as a CI step.

Spec: [docs/spec.md](docs/spec.md). Build: `make build` · test: `make test` · lint: `make lint`.
