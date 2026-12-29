// Package channelkeys stores read-only control-plane credentials separately
// from provider_credentials. Nothing in the order path reads this file.
package channelkeys

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"relay/internal/domain/identity"
)

const purpose = "relay/admin/readonly-accounts/v1"

type Credential = identity.ChannelCredential

type Store struct {
	dir  *os.File
	path string
	aead cipher.AEAD
}

// One admin process owns a local vault. Refuse concurrent writers, unreadable
// ciphertext and unsafe directories rather than resetting a user's keys.
func Open(root string, master []byte) (*Store, error) {
	if len(master) != 32 {
		return nil, errors.New("missing master key")
	}
	key, err := hkdf.Key(sha256.New, master, nil, purpose, 32)
	if err != nil {
		return nil, err
	}
	defer clear(key)
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(b)
	if err != nil {
		return nil, err
	}
	path := filepath.Join(root, "readonly-accounts")
	if err := os.MkdirAll(path, 0700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, errors.New("unsafe vault directory")
	}
	dir, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		dir.Close()
		return nil, err
	}
	return &Store{dir: dir, path: filepath.Join(path, "keys.enc"), aead: aead}, nil
}

func (s *Store) Close() error { return s.dir.Close() }

func (s *Store) Load() ([]Credential, error) {
	fi, err := os.Lstat(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0077 != 0 || fi.Size() > 4<<20 {
		return nil, errors.New("invalid credential file")
	}
	data, err := os.ReadFile(s.path)
	if err != nil {
		return nil, err
	}
	plain, err := s.aead.Open(nil, nil, data, []byte(purpose))
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	var cfg []Credential
	if err = json.Unmarshal(plain, &cfg); err != nil {
		return nil, err
	}
	return cfg, nil
}

func (s *Store) Save(cfg []Credential) error {
	plain, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	defer clear(plain)
	data := s.aead.Seal(nil, nil, plain, []byte(purpose))
	if len(data) > 4<<20 {
		return errors.New("credential file size limit reached")
	}
	f, err := os.CreateTemp(s.dir.Name(), ".pending-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	if err = os.Rename(f.Name(), s.path); err != nil {
		return err
	}
	_ = s.dir.Sync()
	return nil
}
