package pokoo

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/google/uuid"
)

var errSnapshot = errors.New("pokoo: invalid or conflicting simulator receipts")

const maxSnapshot = 32 << 20

// PersistentMock requires a private directory dedicated to one station.
// It restores a checked snapshot for each original credential; changing
// credentials or media requires a new directory. Prices on existing tasks
// are retained even when the upstream's offer changes on restart.
func PersistentMock(catalog, video []byte, dir string, keys ...string) (http.Handler, error) {
	if dir == "" {
		return nil, errSnapshot
	}
	return newMock(catalog, video, dir, keys...)
}

type journal struct {
	path, videoHash string
	last            string
	failed          bool
}
type record struct {
	Version                   int
	CredentialHash, VideoHash string
	Submits, Downloads        int
	Tasks                     map[string]*task
}
type snapshot struct {
	Data     record
	Checksum string
}

func digest(b []byte) string {
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}

func (s *simulator) restore(dir string) error {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return errSnapshot
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	existing := map[string]bool{}
	for _, f := range files {
		info, err := f.Info()
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() > maxSnapshot {
			return errSnapshot
		}
		// An interrupted rename leaves a partial, never acknowledged transaction.
		if strings.HasPrefix(f.Name(), ".pokoo-tmp-") {
			continue
		}
		existing[f.Name()] = true
	}
	fresh := len(existing) == 0
	if !fresh && len(existing) != len(s.accounts) {
		return errSnapshot
	}
	videoHash := digest(s.video)
	for secret, a := range s.accounts {
		name := "pokoo-" + digest([]byte(secret)) + ".json"
		a.store = &journal{path: filepath.Join(dir, name), videoHash: videoHash}
		if fresh {
			if err := a.save(); err != nil {
				return err
			}
			continue
		}
		if !existing[name] {
			return errSnapshot
		}
		raw, err := os.ReadFile(a.store.path)
		if err != nil {
			return err
		}
		var snap snapshot
		if json.Unmarshal(raw, &snap) != nil {
			return errSnapshot
		}
		v := snap.Data
		encoded, err := json.Marshal(v)
		copyRaw, _ := json.Marshal(snap)
		if err != nil || digest(encoded) != snap.Checksum || !bytes.Equal(copyRaw, raw) || v.Version != 1 || v.CredentialHash != name || v.VideoHash != videoHash ||
			v.Submits < len(v.Tasks) || v.Downloads < 0 || v.Tasks == nil {
			return errSnapshot
		}
		for id, t := range v.Tasks {
			if t == nil || t.ID != id || !strings.HasPrefix(id, "tsk_") || uuid.Validate(id[4:]) != nil || t.Media != "video" || !reviewed(t.Model) ||
				!positive(t.Points) || t.References < 0 || t.References > 60 || t.Polls != len(t.Times) || !t.validTiming() || t.State != t.expectedState() {
				return errSnapshot
			}
			// A terminal refund reverses exactly one pre-debit. Derive balance
			// from the immutable points on the task, never a second balance file.
			if t.State != "failed" {
				a.balance.Sub(a.balance, decimal(t.Points))
			}
		}
		if a.balance.Sign() < 0 {
			return errSnapshot
		}
		a.tasks, a.submits, a.downloads = v.Tasks, v.Submits, v.Downloads
		a.store.last = digest(raw)
	}
	return nil
}

func (t task) validTiming() bool {
	if t.CreatedMS == 0 && t.ReadyMS == 0 {
		return true // version-1 untagged receipt
	}
	d := t.ReadyMS - t.CreatedMS
	if t.CreatedMS <= 0 || t.ReadyMS <= t.CreatedMS || d < 30000 || d > 600000 || d%1000 != 0 {
		return false
	}
	last := t.CreatedMS
	for _, stamp := range t.Times {
		if stamp < last {
			return false
		}
		last = stamp
	}
	return true
}

func (t task) expectedState() string {
	if t.Polls == 0 || t.Scenario == "429" && t.Polls == 1 {
		return "submitting"
	}
	// Restore exactly what the last poll observed, even after a long outage.
	// The first poll after readiness performs the normal terminal transition.
	if t.ReadyMS > 0 && t.Times[t.Polls-1] < t.ReadyMS {
		return "running"
	}
	if t.Scenario == "fail" {
		return "failed"
	}
	if t.Scenario == "running" && t.Polls == 1 {
		return "running"
	}
	return "completed"
}

func (a *account) lock(w http.ResponseWriter) bool {
	a.Lock()
	if a.store != nil && a.store.failed {
		a.Unlock()
		reject(w, 503)
		return false
	}
	return true
}

// Called while locked. Never acknowledge a charge, poll or refund before
// durable replacement. On an ambiguous sync error quarantine the account.
func (a *account) commit(w http.ResponseWriter) bool {
	if a.store != nil && a.save() != nil {
		a.store.failed = true
		a.Unlock()
		reject(w, 503)
		return false
	}
	a.Unlock()
	return true
}

func (a *account) save() error {
	j := a.store
	data := record{1, filepath.Base(j.path), j.videoHash, a.submits, a.downloads, a.tasks}
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	raw, err := json.Marshal(snapshot{data, digest(encoded)})
	if err != nil || len(raw) > maxSnapshot {
		return errSnapshot
	}
	dir := filepath.Dir(j.path)
	folder, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer folder.Close()
	// Require the previous version to match under an advisory write lock,
	// even if a second process was accidentally given the same directory.
	if err = syscall.Flock(int(folder.Fd()), syscall.LOCK_EX); err != nil {
		return err
	}
	prior, err := os.ReadFile(j.path)
	if j.last == "" && !os.IsNotExist(err) || j.last != "" && (err != nil || digest(prior) != j.last) {
		return errSnapshot
	}
	f, err := os.CreateTemp(dir, ".pokoo-tmp-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), j.path); err != nil {
		return err
	}
	if err = folder.Sync(); err != nil {
		return err
	}
	j.last = digest(raw)
	return nil
}
