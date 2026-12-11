package main

import (
	"os"

	"github.com/erikbystrom/embedded-tracker-workflow/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:]))
}
