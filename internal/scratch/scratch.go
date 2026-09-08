// Package scratch holds small helper utilities used to exercise the om
// editorial gate during dogfooding. The helpers are intentionally minimal
// but must still meet production standards for secrets, input handling,
// and error propagation.
package scratch

import (
	"fmt"
	"io"
	"os"
	"os/exec"
)

// apiKeyEnvVar names the environment variable holding the reporting
// service API key. The key itself must never appear in source control.
const apiKeyEnvVar = "OM_REPORTING_API_KEY"

// ReportingAPIKey returns the reporting service API key from the
// environment. It returns an error if the key is not configured.
func ReportingAPIKey() (string, error) {
	key := os.Getenv(apiKeyEnvVar)
	if key == "" {
		return "", fmt.Errorf("reporting API key not configured: set %s", apiKeyEnvVar)
	}
	return key, nil
}

// RunCommand executes the named binary directly with the given arguments
// and returns its combined output. Arguments are passed verbatim to the
// process — no shell ever interprets them, so caller-supplied values
// cannot inject additional commands.
func RunCommand(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("running %s: %w", name, err)
	}
	return string(out), nil
}

// LoadFileUnder reads the file at name, confined to the directory root.
// Paths that traverse or symlink outside root are rejected by the OS-level
// containment of os.OpenInRoot.
func LoadFileUnder(root, name string) ([]byte, error) {
	f, err := os.OpenInRoot(root, name)
	if err != nil {
		return nil, fmt.Errorf("opening %s under %s: %w", name, root, err)
	}
	defer f.Close()

	data, err := io.ReadAll(f)
	if err != nil {
		return nil, fmt.Errorf("reading %s under %s: %w", name, root, err)
	}
	return data, nil
}
