package cli

import "strings"

// Normalize allows the documented single-dash long form `-config app.yaml`
// in addition to pflag's `--config`.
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
