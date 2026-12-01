// Package configfile 加载 YAML 配置并渲染 ${ENV} 引用。
package configfile

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v2"
)

// Load 读取 YAML 文件并使用进程环境渲染 ${ENV}。
func Load(path string) (map[string]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := yaml.Unmarshal([]byte(os.ExpandEnv(string(raw))), &out); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return out, nil
}

// LoadInto 将 YAML 严格解码到 out，并拒绝未知字段。
func LoadInto(path string, out any) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := yaml.UnmarshalStrict([]byte(os.ExpandEnv(string(raw))), out); err != nil {
		return fmt.Errorf("parse %s: %w", path, err)
	}
	return nil
}
