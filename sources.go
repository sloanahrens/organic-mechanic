// Package omsource embeds om's sources so that tests which build om in a
// subprocess carry its sources, keying the test cache on them.
package omsource

import "embed"

// Files holds go.mod and the cmd and internal source trees. A test reads them
// so its cached result depends on the code it builds and runs in a subprocess.
//
// The module has no dependencies and so no go.sum: adding one changes go.mod.
// go:embed skips files named with a leading '.' or '_' and symlinks; cmd and
// internal hold none, and go build ignores such source files too.
//
//go:embed go.mod cmd internal
var Files embed.FS
