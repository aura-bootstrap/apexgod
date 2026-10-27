// dumpdefaults prints the strict, offline V3 development configuration.
package main

import (
	"encoding/json"
	"fmt"
	"os"

	"fengshen-slicer/internal/v3"
)

func main() {
	out, err := json.MarshalIndent(v3.DefaultConfig(), "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Println(string(out))
}
