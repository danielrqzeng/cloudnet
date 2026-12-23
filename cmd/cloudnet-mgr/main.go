package main

import (
	"fmt"
	"os"

	appmgr "github.com/danielrqzeng/cloudnet/internal/app/mgr"
)

func main() {
	if err := appmgr.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
