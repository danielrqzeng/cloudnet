package meshclient

import (
	"errors"
	"testing"
)

func TestNoticeWithoutLink(t *testing.T) {
	c := New(Config{NodeID: 400})
	if err := c.Notice(300, "config"); !errors.Is(err, ErrNoLink) {
		t.Fatalf("Notice() error = %v, want ErrNoLink", err)
	}
	if err := c.Notice(0, "config"); err != nil {
		t.Fatalf("zero target should be ignored: %v", err)
	}
}
