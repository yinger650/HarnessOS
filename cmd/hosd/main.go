// hosd reserves the daemon entry point for B05. No socket or process is started yet.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("hosd 0.1.0-dev")
		return
	}
	fmt.Fprintln(os.Stderr, "usage: hosd --version (daemon unavailable in this build)")
	os.Exit(2)
}
