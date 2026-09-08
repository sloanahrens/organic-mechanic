package main

import (
	"fmt"
	"os"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "version" {
		fmt.Println("om version", version)
		return
	}
	fmt.Fprintln(os.Stderr, "om: editorial reviewer — commands land in M1; see docs/spec.md")
	os.Exit(2)
}
