package main

import (
	"fmt"
	"os"

	appproxy "github.com/danielrqzeng/cloudnet/internal/app/proxy"
)

func main() {
	if err := appproxy.Run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
