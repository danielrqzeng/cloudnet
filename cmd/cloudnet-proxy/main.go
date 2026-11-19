package main

import (
	"fmt"
	"os"

	appproxy "github.com/yourorg/cloudnet/internal/app/proxy"
)

func main() {
	cmd := appproxy.NewCommand()
	cmd.Use = "cloudnet-proxy"
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
