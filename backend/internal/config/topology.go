package config

import (
	"fmt"
	"os"
	"strconv"
)

// Topology separates a replica's private listener from the shared endpoints
// used by browsers, other services and the local StarCreate simulator.
type Topology struct {
	API, Admin, Transfer, Mock, Worker string
	listen                             string
}

func (t Topology) Bind(service string) string {
	if t.listen != "" {
		return t.listen
	}
	return service
}

func (t Topology) Origin() string { return "http://" + t.API }

// Only decimal ports may vary. Neither the bind address nor any upstream
// host, path or scheme may be configured through the environment.
func address(key, fallback string) (string, error) {
	raw, ok := os.LookupEnv(key)
	if !ok {
		return fallback, nil
	}
	port, err := strconv.ParseUint(raw, 10, 16)
	if err != nil || port == 0 || strconv.FormatUint(port, 10) != raw {
		return "", fmt.Errorf("invalid %s: expected port 1-65535", key)
	}
	return "127.0.0.1:" + raw, nil
}

func LocalTopology() (Topology, error) {
	t := Topology{API: API, Admin: Admin, Transfer: Transfer, Mock: Mock, Worker: Worker}
	for _, entry := range []struct {
		key  string
		addr *string
	}{
		{"RELAY_API_PORT", &t.API}, {"RELAY_ADMIN_PORT", &t.Admin},
		{"RELAY_TRANSFER_PORT", &t.Transfer}, {"RELAY_MOCK_PORT", &t.Mock},
		{"RELAY_LISTEN_PORT", &t.listen},
	} {
		addr, err := address(entry.key, *entry.addr)
		if err != nil {
			return Topology{}, err
		}
		*entry.addr = addr
	}
	return t, nil
}

// LocalObjectPrefix is also used by the wire validator, which runs without
// process credentials in the standalone mock. Invalid ports fail closed.
func LocalObjectPrefix() string {
	addr, err := address("RELAY_API_PORT", API)
	if err != nil {
		return ""
	}
	return "http://" + addr + "/objects/"
}
