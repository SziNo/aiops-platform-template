// Command analyzer is the AIOps platform's incident analyzer (docs/aiops/design.md).
//
// P0: only the frame. P2 adds `replay` (the recorded dataset, scored offline); P5 the webhook and the live collectors.
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/version"
)

func main() {
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Println(version.String())
		return
	}

	fmt.Fprintln(os.Stderr, "nothing to do yet: the analyzer's commands come in phase P2 (docs/aiops/design.md)")
	os.Exit(2)
}
