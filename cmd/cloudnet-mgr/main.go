package main

import (
	"fmt"
	"os"

	appmgr "github.com/danielrqzeng/cloudnet/internal/app/mgr"
)

func main() {
	cmd := appmgr.NewCommand()
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
