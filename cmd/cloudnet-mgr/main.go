package main

import (
	"fmt"
	"os"

	"github.com/danielrqzeng/cloudnet/internal/cli"

	appmgr "github.com/danielrqzeng/cloudnet/internal/app/mgr"
)

func main() {
	cmd := appmgr.NewCommand()
	cmd.SetArgs(cli.Normalize(os.Args[1:]))
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
