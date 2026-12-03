# organic-mechanic

`om` is an editorial code reviewer. Point it at a branch or a diff and it returns a structured verdict: a score, findings, and approve or request_changes, with the exit code carrying the decision (0 approve, 1 request_changes, 2 execution error). It runs standalone, as a CI step, or as the editorial gate of a Gas Town landing ([how a landing uses it](docs/landing.md)).

## Part of Gas Town

This repository is one part of Gas Town.

- [the whole system](https://github.com/sloanahrens/gastown/blob/main/docs/overview.md): start here.
- [gastown](https://github.com/sloanahrens/gastown): the orchestrator that runs the work and lands it.
- [history-man](https://github.com/sloanahrens/history-man): supplies history context for a review.

## Use

```
om review --base origin/main                  # what HEAD added since its merge base with origin/main
om review --branch feature                    # a branch against the default branch
git diff | om review --stdin                  # a unified diff
om review --base origin/main --out verdict.json --threshold 0.7
```

`--base` diffs from the merge base, so work that landed on the base after the branch point is not reported as removed. The verdict JSON goes to standard output (or `--out`) and a human-readable summary to standard error. `om version` prints the commit the binary was built from.

`make build` compiles `bin/om`, `make install` installs it, `make gate` is lint then test.

## The reviewer backend

`om` never talks to a model itself. It runs a configured command, writes the prompt to its standard input and reads one JSON verdict document from its standard output, so any model behind any CLI is one config entry. The default is the `claude` CLI limited to the read-only tools Read, Grep and Glob, because the reviewed checkout is untrusted. The backend is operator configuration (the user file or `--backend`); a `.om.json` in the reviewed repository cannot set it. The full protocol, the tolerated deviations, the confinement and the withheld environment variables are in the [spec](docs/spec.md#the-reviewer-backend).

## Configuration

Settings merge from, highest first: flags, `.om.json` at the repository root, the user file (`$XDG_CONFIG_HOME/om/config.json`, else `~/.config/om/config.json`), and the defaults. A malformed file is an error. Example `.om.json`:

```json
{
  "threshold": 0.6,
  "depth": "standard",
  "timeout": 300,
  "rubric": [
    {"name": "correctness", "weight": 2, "guidance": "does the change do what it claims?"},
    {"name": "tests", "weight": 1}
  ],
  "context_file": "docs/REVIEW-CONTEXT.md"
}
```

Keys: `threshold`, `depth`, `timeout`, `rubric`, `context`, `context_file`, `commit_log_max_bytes`, and the operator-only `backend` and `history_man`. Their meaning and defaults are in the [spec](docs/spec.md#configuration).

## More

- [docs/spec.md](docs/spec.md): flags, the verdict document, rework rounds, the backend protocol, configuration.
- [docs/architecture.md](docs/architecture.md): how the packages fit together.
- [docs/landing.md](docs/landing.md): how a change lands in this repository.
- [contrib/gastown](contrib/gastown/README.md): the retired refinery overlay, kept for forks.
