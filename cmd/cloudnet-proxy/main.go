package main

import (
	"fmt"
	"os"

	appproxy "github.com/danielrqzeng/cloudnet/internal/app/proxy"
)

func main() {
	cmd := appproxy.NewCommand()
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
