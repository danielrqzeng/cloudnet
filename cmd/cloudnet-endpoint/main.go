package main

import (
	"fmt"
	"os"

	"github.com/danielrqzeng/cloudnet/internal/cli"

	appendpoint "github.com/danielrqzeng/cloudnet/internal/app/endpoint"
)

func main() {
	cmd := appendpoint.NewCommand()
	cmd.SetArgs(cli.Normalize(os.Args[1:]))
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
