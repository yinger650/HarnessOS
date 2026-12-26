// hos validates offline input. The control-plane client is added in B05.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"github.com/yinger650/HarnessOS/contracts"
)

func main() {
	if len(os.Args) == 2 && os.Args[1] == "--version" {
		fmt.Println("hos 0.1.0-dev")
		return
	}
	if len(os.Args) != 3 || os.Args[1] != "validate" {
		fmt.Fprintln(os.Stderr, "usage: hos --version | hos validate FILE")
		os.Exit(2)
	}
	result := contracts.Validation{Warnings: []string{"OFFLINE_ONLY"}, FieldErrors: []string{}}
	file, err := os.Open(os.Args[2])
	if err != nil {
		result.FieldErrors = append(result.FieldErrors, "UNREADABLE")
	} else {
		_, err = contracts.ParseManifest(file)
		file.Close()
		if err != nil {
			result.FieldErrors = append(result.FieldErrors, err.Error())
		}
	}
	result.Valid = len(result.FieldErrors) == 0
	if json.NewEncoder(os.Stdout).Encode(result) != nil {
		os.Exit(5)
	}
	if !result.Valid {
		os.Exit(2)
	}
}
