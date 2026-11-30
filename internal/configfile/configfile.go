// Package configfile loads a small YAML file, renders ${ENV} references, and
// applies values to Cobra flags that were not explicitly set on the command
// line. Command-line flags always win over the file.
package configfile

import (
	"fmt"
	"os"
	"sort"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"gopkg.in/yaml.v2"
)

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

// Apply binds lowerCamelCase YAML keys to kebab-case flags.
func Apply(cmd *cobra.Command, path string) error {
	if path == "" {
		return nil
	}
	cfg, err := Load(path)
	if err != nil {
		return err
	}
	flags := cmd.Flags()
	keys := make([]string, 0, len(cfg))
	for k := range cfg {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		name := camelToKebab(key)
		flag := flags.Lookup(name)
		if flag == nil {
			return fmt.Errorf("config %s: unknown key %q", path, key)
		}
		if flag.Changed {
			continue // CLI wins
		}
		values, err := stringValues(cfg[key])
		if err != nil {
			return fmt.Errorf("config %s: %s: %w", path, key, err)
		}
		for _, value := range values {
			if err := flag.Value.Set(value); err != nil {
				return fmt.Errorf("config %s: %s=%q: %w", path, key, value, err)
			}
		}
	}
	return nil
}

func camelToKebab(s string) string {
	runes := []rune(s)
	var out []rune
	for i, r := range runes {
		if r < 'A' || r > 'Z' {
			out = append(out, r)
			continue
		}
		if i > 0 {
			prev := runes[i-1]
			nextLower := i+1 < len(runes) && runes[i+1] >= 'a' && runes[i+1] <= 'z'
			if (prev >= 'a' && prev <= 'z') || (prev >= '0' && prev <= '9') || ((prev >= 'A' && prev <= 'Z') && nextLower) {
				out = append(out, '-')
			}
		}
		out = append(out, r+('a'-'A'))
	}
	return string(out)
}

func stringValues(v any) ([]string, error) {
	switch value := v.(type) {
	case nil:
		return nil, nil
	case []any:
		out := make([]string, 0, len(value))
		for _, item := range value {
			out = append(out, fmt.Sprint(item))
		}
		return out, nil
	case []string:
		return value, nil
	case bool:
		return []string{fmt.Sprintf("%t", value)}, nil
	case string:
		return []string{value}, nil
	case int, int64, uint64, float64:
		return []string{fmt.Sprint(value)}, nil
	default:
		return nil, fmt.Errorf("unsupported value type %T", v)
	}
}

// HideFlagsExcept hides legacy flags so the visible CLI stays small.
func HideFlagsExcept(cmd *cobra.Command, keep ...string) {
	allowed := map[string]bool{}
	for _, name := range keep {
		allowed[name] = true
	}
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if !allowed[f.Name] {
			_ = cmd.Flags().MarkHidden(f.Name)
		}
	})
}
