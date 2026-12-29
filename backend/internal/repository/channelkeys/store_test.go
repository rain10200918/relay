package channelkeys

import (
	"bytes"
	"os"
	"reflect"
	"testing"
	"time"
)

func TestPrivateVault(t *testing.T) {
	root := t.TempDir()
	master := bytes.Repeat([]byte{31}, 32)
	vault, err := Open(root, master)
	if err != nil {
		t.Fatal(err)
	}
	if second, err := Open(root, master); err == nil {
		second.Close()
		t.Fatal("multiple writers")
	}
	rows := []Credential{{ID: "id", Provider: "starcreate", Name: "private-alias", Key: "offline-credential", RetryAt: time.Now().UTC().Add(time.Hour)}}
	if err := vault.Save(rows); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(vault.path)
	fi, statErr := os.Stat(vault.path)
	if err != nil || statErr != nil || fi.Mode().Perm() != 0600 || bytes.Contains(raw, []byte(rows[0].Key)) || bytes.Contains(raw, []byte(rows[0].Name)) {
		t.Fatal("unencrypted or unsafe file")
	}
	if err := vault.Save(rows); err != nil {
		t.Fatal(err)
	}
	fresh, err := os.ReadFile(vault.path)
	if err != nil || bytes.Equal(raw, fresh) {
		t.Fatal("rewrite failed")
	}
	vault.Close()
	vault, err = Open(root, master)
	if err != nil {
		t.Fatal(err)
	}
	got, err := vault.Load()
	if err != nil || !reflect.DeepEqual(rows, got) {
		t.Fatal("credentials lost after restart")
	}
	vault.Close()
	wrong, err := Open(root, make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wrong.Load(); err == nil {
		t.Fatal("different master should not load")
	}
	wrong.Close()
	if err := os.WriteFile(vault.path, []byte("corrupt"), 0600); err != nil {
		t.Fatal(err)
	}
	vault, err = Open(root, master)
	if err != nil {
		t.Fatal(err)
	}
	defer vault.Close()
	if _, err := vault.Load(); err == nil {
		t.Fatal("corrupt file accepted")
	}
}
