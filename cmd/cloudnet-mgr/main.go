package main

import (
	"fmt"
	"os"

	appmgr "github.com/yourorg/cloudnet/internal/app/mgr"
)

func main() {
	cmd := appmgr.NewCommand()
	cmd.Use = "cloudnet-mgr"
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
