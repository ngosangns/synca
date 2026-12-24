package main

import (
	"os"

	"github.com/ngosangns/synca/go/internal/cli"
	"github.com/ngosangns/synca/go/internal/updater"
)

func main() {
	// Once, in a terminal: how to add the window app (see updater.WindowNotice).
	if len(os.Args) < 2 || os.Args[1] != "update" {
		updater.WindowNotice(os.Stderr)
	}
	if code := cli.Finish(cli.Run(os.Args[1:]), os.Stderr); code != 0 {
		os.Exit(code)
	}
}
