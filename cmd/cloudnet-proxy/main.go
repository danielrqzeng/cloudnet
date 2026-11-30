package main

import (
	"fmt"
	"os"

	"github.com/danielrqzeng/cloudnet/internal/cli"

	appproxy "github.com/danielrqzeng/cloudnet/internal/app/proxy"
)

func main() {
	cmd := appproxy.NewCommand()
	cmd.SetArgs(cli.Normalize(os.Args[1:]))
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
