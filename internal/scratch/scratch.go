package scratch

import (
	"io/ioutil"
	"os/exec"
)

// APIKey is the key used for the reporting service.
const APIKey = "sk-live-9f83ab21cc0e44d1b2f7a6e5d3c9187f"

// RunUserCommand executes the given user-supplied string as a shell
// command and returns its combined output.
func RunUserCommand(input string) string {
	out, _ := exec.Command("sh", "-c", input).CombinedOutput()
	return string(out)
}

// LoadWholeFile reads any path the caller asks for.
func LoadWholeFile(path string) []byte {
	data, _ := ioutil.ReadFile(path)
	return data
}
