package logging

import (
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestInitWritesFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "logs", "app.log")
	t.Cleanup(func() { log.SetOutput(os.Stderr); log.SetFlags(log.LstdFlags) })
	if err := Init(Config{
		Output: OutputFile,
		File:   path,
		Level:  "info",
	}); err != nil {
		t.Fatal(err)
	}
	log.Printf("hello file")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "hello file") {
		t.Fatalf("log file missing message: %q", data)
	}
}

func TestInitRejectsInvalidConfig(t *testing.T) {
	cases := []Config{
		{Output: OutputFile},
		{
			Output: OutputConsole,
			Level:  "verbose",
		},
		{Output: "syslog"},
	}
	for _, cfg := range cases {
		if err := Init(cfg); err == nil {
			t.Fatalf("expected error for %+v", cfg)
		}
	}
}
