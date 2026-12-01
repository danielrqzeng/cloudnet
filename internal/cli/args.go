package cli

import "strings"

// Normalize 除了支持 pflag 的 `--config`，还允许文档中记载的
// 单横线长格式 `-config app.yaml`。
func Normalize(args []string) []string {
	out := make([]string, len(args))
	copy(out, args)
	for i, arg := range out {
		if arg == "-config" {
			out[i] = "--config"
			continue
		}
		if strings.HasPrefix(arg, "-config=") {
			out[i] = "--config=" + strings.TrimPrefix(arg, "-config=")
		}
	}
	return out
}
