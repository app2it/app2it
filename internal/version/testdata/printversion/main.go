// printversion prints version.String(); version_test.go builds it with the
// release linker flag.
package main

import (
	"fmt"

	"github.com/app2it/app2it/internal/version"
)

func main() { fmt.Print(version.String()) }
