// Package config holds the local process topology. No upstream URL override is
// accepted by this build: a real API key must never turn a local test into a paid job.
package config

import (
	"crypto/aes"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"

	"github.com/joho/godotenv"
)

const (
	API      = "127.0.0.1:8810"
	Mock     = "127.0.0.1:8811"
	Admin    = "127.0.0.1:8812"
	Transfer = "127.0.0.1:8813"
	Worker   = "127.0.0.1:8814"
	Origin   = "http://" + API
)

type Config struct {
	Ports                                  Topology
	Root, CustomerKey, AdminKey, BrokerURL string
	Master                                 []byte
}

func Load(role string) (Config, error) {
	var cfg Config
	root, err := filepath.Abs(".run")
	if err != nil {
		return cfg, err
	}
	if err := godotenv.Load(".env"); err != nil {
		return cfg, errors.New("cannot load .env, run scripts/start.sh")
	}
	cfg.Ports, err = LocalTopology()
	if err != nil {
		return cfg, err
	}
	cfg.Root = root
	if role == "admin" {
		// Only the isolated load lab has a static operator token.
		if os.Getenv("RELAY_MULTI_LAB") == "1" {
			cfg.AdminKey = os.Getenv("RELAY_ADMIN_KEY")
			if len(cfg.AdminKey) < 32 {
				return Config{}, errors.New("invalid lab admin key")
			}
		}
		// Fail closed for the read-only account vault if an older admin-only
		// environment lacks a master. The anonymous feed remains available.
		if key, e := hex.DecodeString(os.Getenv("RELAY_MASTER_KEY")); e == nil && len(key) == 32 {
			cfg.Master = key
		}
		return cfg, nil
	}
	if role == "api" || role == "transfer" {
		cfg.CustomerKey = os.Getenv("RELAY_API_KEY")
		if len(cfg.CustomerKey) < 32 {
			return Config{}, errors.New("invalid customer key")
		}
	}
	if role == "worker" {
		cfg.BrokerURL = os.Getenv("RABBITMQ_URL")
		if cfg.BrokerURL == "" {
			cfg.BrokerURL = "amqp://relay:relay-local-only@127.0.0.1:56831/"
		}
	}
	cfg.Master, err = hex.DecodeString(os.Getenv("RELAY_MASTER_KEY"))
	if err != nil || len(cfg.Master) != 32 {
		return Config{}, errors.New("invalid relay master key")
	}
	return cfg, nil
}
func (c Config) Vault() (cipher.AEAD, error) {
	block, err := aes.NewCipher(c.Master)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
