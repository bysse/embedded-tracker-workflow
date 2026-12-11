package main

import (
	"os"

	"github.com/bysse/embedded-tracker-workflow/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:]))
}
