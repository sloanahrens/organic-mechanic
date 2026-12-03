# Working on om

`om` is an editorial code reviewer: point it at a branch, a diff or stdin and it
returns a structured verdict — a score, findings and approve or request_changes —
carried in its exit code. It runs standalone, as a CI step, or as the gate on a
Gas Town landing.

Setup, configuration and the reviewer backend contract are in [README.md](README.md);
how the packages fit together is in [docs/architecture.md](docs/architecture.md).
Read both before changing behavior here.

## Commands

`make build` compiles `bin/om`, stamping the source commit so `om version` names it.
`make test` runs `go test ./...`, then the hygiene scan uncached.
`make lint` fails on any `gofmt` difference, then runs `go vet ./...`.
`make gate` runs lint then test; it is the pre-submit and landing gate.
`make install` builds and installs the binary and nothing else.

## Rules the tests enforce

`internal/hygiene` scans every file git lists: tracked files, and untracked files
`.gitignore` does not hide. It refuses the operator's name, a home-directory
path, a personal email address, and a binary file. The blocked names are held only as SHA-256 digests in
`internal/hygiene/blocked.sha256`, so a finding names the file, the line and the
rule, never the text that matched. Write "the operator" where a person is meant.

An excuse in `DefaultAllow` (empty today) covers one exact line (by SHA-256) or one binary path
and must carry a reason; a stale excuse fails the scan. A scan that loads no
digests or no rules refuses to run rather than report clean.
