package appmgr

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

func newVersionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   types.CommandVersion,
		Short: "Print version",
		Run: func(cmd *cobra.Command, args []string) {
			fmt.Printf("%s %s\n", types.AppName, types.Version)
		},
	}
}
