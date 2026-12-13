package infraconfig

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOutboxConfig(t *testing.T) {
	for _, path := range []string{"../../../configs/config.yaml", "../../../configs/config.docker.yaml"} {
		c, err := LoadConfig(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Outbox.Validate(); err != nil {
			t.Fatal(err)
		}
	}
	p := filepath.Join(t.TempDir(), "old.yaml")
	if err := os.WriteFile(p, []byte("port: 8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(p)
	if err != nil || c.Outbox != DefaultOutbox() {
		t.Fatalf("legacy settings: %v", err)
	}
	if err := os.WriteFile(p, []byte("outbox:\n  poll: 120ms\n  concurrency: 2\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err = LoadConfig(p)
	if err != nil || c.Outbox.Poll != 120*time.Millisecond || c.Outbox.Concurrency != 2 || c.Outbox.Validate() != nil {
		t.Fatalf("partial settings: %v", err)
	}
	c.Outbox.Lease = time.Second
	if c.Outbox.Validate() == nil {
		t.Fatal("unsafe lease accepted")
	}
}
