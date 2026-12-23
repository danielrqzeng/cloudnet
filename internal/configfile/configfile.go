// Package configfile 使用 viper 加载 YAML 配置并渲染 ${ENV} 引用。
package configfile

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/viper"
)

// Load 读取 YAML 文件，渲染进程环境变量后写入 viper 的全局实例。
// 调用方直接使用 viper.Get/Unmarshal，不再传递配置实例。
func Load(path string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	viper.Reset()
	viper.SetConfigType("yaml")
	rendered := os.ExpandEnv(string(raw))
	if err := viper.ReadConfig(strings.NewReader(rendered)); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}
