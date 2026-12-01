// Package configfile loads YAML configuration and renders ${ENV} references.
package configfile

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v2"
)

// Load reads a YAML file and renders ${ENV} using the process environment.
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

// LoadInto strictly decodes YAML into out and rejects unknown fields.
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
