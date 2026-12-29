package config

import (
	"os"
	"testing"
)

func TestLocalTopology(t *testing.T) {
	for _, key := range []string{"RELAY_LISTEN_PORT", "RELAY_API_PORT", "RELAY_ADMIN_PORT", "RELAY_TRANSFER_PORT", "RELAY_MOCK_PORT"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	ports, err := LocalTopology()
	if err != nil || ports.API != API || ports.Admin != Admin || ports.Mock != Mock || ports.Transfer != Transfer || ports.Worker != Worker || ports.Origin() != Origin || ports.Bind(ports.Worker) != Worker {
		t.Fatal(ports, err)
	}
	t.Setenv("RELAY_API_PORT", "8910")
	t.Setenv("RELAY_MOCK_PORT", "8911")
	t.Setenv("RELAY_ADMIN_PORT", "8912")
	t.Setenv("RELAY_TRANSFER_PORT", "8913")
	t.Setenv("RELAY_LISTEN_PORT", "15880")
	ports, err = LocalTopology()
	if err != nil || ports.Origin() != "http://127.0.0.1:8910" || ports.Admin != "127.0.0.1:8912" || ports.Transfer != "127.0.0.1:8913" || ports.Mock != "127.0.0.1:8911" || ports.Bind(ports.API) != "127.0.0.1:15880" || LocalObjectPrefix() != ports.Origin()+"/objects/" {
		t.Fatal(ports, err)
	}
}

func TestLocalPortsFailClosed(t *testing.T) {
	for _, key := range []string{"RELAY_LISTEN_PORT", "RELAY_API_PORT", "RELAY_ADMIN_PORT", "RELAY_TRANSFER_PORT", "RELAY_MOCK_PORT"} {
		t.Run(key, func(t *testing.T) {
			for _, bad := range []string{"", "0", "65536", "00001", "-1", "+123", "88 10", "8811/", "0.0.0.0:8811", "8811@external.test", "https://example.org"} {
				t.Setenv(key, bad)
				if _, err := LocalTopology(); err == nil {
					t.Errorf("accepted %q", bad)
				}
				if key == "RELAY_API_PORT" && LocalObjectPrefix() != "" {
					t.Errorf("invalid object prefix for %q", bad)
				}
			}
		})
	}
}
