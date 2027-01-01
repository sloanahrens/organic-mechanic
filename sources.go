// Package omsource embeds om's sources so that tests which build om in a
// subprocess carry its sources, keying the test cache on them.
package omsource

import "embed"

// Files holds the cmd and internal source trees. A test reads them so its
// cached result depends on the code it builds and runs in a subprocess.
//
//go:embed cmd internal
var Files embed.FS
