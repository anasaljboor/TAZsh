// Command tazsh is a local-first SSH client and terminal.
package main

import "fmt"

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	fmt.Println("tazsh", version)
}
