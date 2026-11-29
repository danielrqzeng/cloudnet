package main

import (
	"fmt"
	"os"

	appendpoint "github.com/danielrqzeng/cloudnet/internal/app/endpoint"
)

func main() {
	cmd := appendpoint.NewCommand()
	if err := cmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
