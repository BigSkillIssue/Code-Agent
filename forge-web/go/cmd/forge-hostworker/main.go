// Command forge-hostworker is the Linux host worker of Forge Web. So far it only reports its version; the
// commands of the Python worker follow with the cards that port them.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
)

const name = "forge-hostworker"

// version is a variable, not a constant, so a release build can set it with
// -ldflags "-X main.version=1.2.3"; nothing else writes it.
var version = "0.0.0-dev"

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run parses the arguments and returns the exit code, so the tests drive the program without a process.
func run(args []string, stdout, stderr io.Writer) int {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	showVersion := flags.Bool("version", false, "print the version and exit")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() > 0 {
		fmt.Fprintf(stderr, "unexpected argument %q\n", flags.Arg(0))
		return 2
	}
	if *showVersion {
		fmt.Fprintf(stdout, "%s %s\n", name, version)
		return 0
	}
	flags.Usage()
	return 2
}
