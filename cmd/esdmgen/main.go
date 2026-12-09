// Command esdmgen is the Go generator of the ESDM family: an ESDM model in, a runnable Go app out.
package main

import (
	"os"

	"github.com/r-sw-eet/esdm-2-golang/internal/emit"
)

func main() {
	os.Exit(emit.Main(os.Args[1:], os.Stdout, os.Stderr))
}
