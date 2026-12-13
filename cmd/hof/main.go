package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/ramory-l/hof/internal/cli"
)

var (
	version = "dev"
	commit  = ""
	date    = ""
)

func main() {
	app := cli.App{
		Build: cli.BuildInfo{
			Version: version,
			Commit:  commit,
			Date:    date,
		},
	}

	if err := app.Run(os.Args[1:]); err != nil {
		var exitErr cli.ExitError
		if errors.As(err, &exitErr) {
			os.Exit(exitErr.Code)
		}
		fmt.Fprintf(os.Stderr, "hof: %v\n", err)
		os.Exit(1)
	}
}
