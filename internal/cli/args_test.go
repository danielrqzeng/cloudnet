package cli

import "testing"

func TestNormalizeConfig(t *testing.T) {
	got := Normalize([]string{"-config", "app.yaml", "-config=x.yaml", "--config", "ok.yaml"})
	want := []string{"--config", "app.yaml", "--config=x.yaml", "--config", "ok.yaml"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
