// Command analyzer is the AIOps platform's incident analyzer (docs/aiops/design.md).
//
//	analyzer replay -in <collection> [-set dev] -out <answers> [-method rules|naive]
//	analyzer score  -in <collection> [-set dev] -answers <answers>
//	analyzer -version
//
// A collection is a folder of incident snapshots with their truth (docs/aiops/formats.md).
package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/run"
	"github.com/SziNo/aiops-platform-template/apps/analyzer/internal/version"
)

const usage = `usage:
  analyzer replay -in <collection> [-set dev|holdout] -out <answers> [-method rules|naive]
  analyzer score  -in <collection> [-set dev|holdout] -answers <answers>
  analyzer -version`

func main() {
	if len(os.Args) > 1 && (os.Args[1] == "-version" || os.Args[1] == "--version") {
		fmt.Println(version.String())
		return
	}
	if len(os.Args) < 2 {
		fail(usage)
	}
	switch os.Args[1] {
	case "replay":
		fs := flag.NewFlagSet("replay", flag.ExitOnError)
		in := fs.String("in", "", "the collection of snapshots")
		set := fs.String("set", "", "dev or holdout (default: both)")
		out := fs.String("out", "", "the folder for the answers")
		method := fs.String("method", "rules", "rules or naive")
		_ = fs.Parse(os.Args[2:])
		if *in == "" || *out == "" {
			fail(usage)
		}
		if err := run.Replay(*in, *set, *out, *method, os.Stderr); err != nil {
			fail(err.Error())
		}
	case "score":
		fs := flag.NewFlagSet("score", flag.ExitOnError)
		in := fs.String("in", "", "the collection of snapshots, with their truth")
		set := fs.String("set", "", "dev or holdout (default: both)")
		answers := fs.String("answers", "", "the folder of the answers")
		_ = fs.Parse(os.Args[2:])
		if *in == "" || *answers == "" {
			fail(usage)
		}
		if err := run.Score(*in, *set, *answers, os.Stdout); err != nil {
			fail(err.Error())
		}
	default:
		fail(usage)
	}
}

func fail(message string) {
	fmt.Fprintln(os.Stderr, message)
	os.Exit(2)
}
