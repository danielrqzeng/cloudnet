package main

import (
	"fmt"
	"os"

	appendpoint "github.com/yourorg/cloudnet/internal/app/endpoint"
)

func main() {
	cmd := appendpoint.NewCommand()
	cmd.Use = "cloudnet-endpoint"
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
