# organic-mechanic

`om` — an editorial code reviewer. Point it at a branch or diff and it returns a
structured verdict: score, findings, approve/request_changes, exit code carrying the
result. Designed to gate a Gas Town refinery via a formula overlay, so request_changes
rides the existing send-back loop; equally usable standalone or as a CI step.

Spec: [docs/spec.md](docs/spec.md). Build: `make build` · test: `make test` · lint: `make lint`.

## Configuration

`om` reads JSON config from two places, merged per field with precedence
**flags > repo file > user file > built-in defaults**:

- **Repo**: `.om.json` at the repository root — per-repo rubric, threshold, backend.
- **User**: `$XDG_CONFIG_HOME/om/config.json`, falling back to `~/.config/om/config.json`.

Both files are optional; a missing file is skipped silently, while a malformed
file (bad JSON, unknown fields, invalid values) is an error.

```json
{
  "threshold": 0.6,
  "depth": "standard",
  "backend": ["claude"],
  "rubric": [
    {"name": "correctness", "weight": 2, "guidance": "does the change do what it claims?"},
    {"name": "tests", "weight": 1}
  ]
}
```

| Field | Meaning | Default |
|-------|---------|---------|
| `threshold` | Score in `[0.0, 1.0]` at or above which a review approves | `0.6` |
| `depth` | Default review depth: `quick`, `standard`, or `deep` | `standard` |
| `backend` | Reviewer command as argv (program + args), run without a shell: prompt in, structured verdict out | `["claude"]` |
| `rubric` | Review criteria: `name` (required), positive `weight`, optional `guidance` passed to the review prompt | empty (generic review) |
