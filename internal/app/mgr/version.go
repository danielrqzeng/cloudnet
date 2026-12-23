package appmgr

import (
	"fmt"

	"github.com/danielrqzeng/cloudnet/internal/types"
)

// runVersion 打印应用名和版本号后退出。
func runVersion() error {
	fmt.Printf("%s %s\n", types.AppName, types.Version)
	return nil
}
