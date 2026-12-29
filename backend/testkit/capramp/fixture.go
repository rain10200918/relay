package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"

	"github.com/google/uuid"
)

type task struct {
	ID     string `json:"id"`
	Tenant int    `json:"tenant"`
	Idem   string `json:"idem"`
	Status string `json:"status"`
}

func terminal(s string) bool { return s == "succeeded" || s == "failed" || s == "canceled" }

type cache struct {
	Names    []string        `json:"tenants"`
	Tasks    []task          `json:"tasks"`
	Unknown  []string        `json:"unknown"`
	Prefixes map[string]bool `json:"prefixes"`
	seen     map[string]bool
	live     int
}

func loadCache(path string, tenants []tenant) (*cache, error) {
	c := &cache{Prefixes: map[string]bool{}, seen: map[string]bool{}}
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		for _, t := range tenants {
			c.Names = append(c.Names, t.Name)
		}
		return c, nil
	}
	if err != nil {
		return nil, err
	}
	if json.Unmarshal(b, c) != nil || len(c.Names) != len(tenants) || c.Prefixes == nil {
		return nil, errors.New("invalid or unrelated private cache")
	}
	for i, name := range c.Names {
		if tenants[i].Name != name {
			return nil, errors.New("cache tenant mismatch")
		}
	}
	for _, t := range c.Tasks {
		if t.Tenant < 0 || t.Tenant >= len(tenants) || uuid.Validate(t.ID) != nil || c.seen[t.ID] {
			return nil, errors.New("invalid or duplicate cached task")
		}
		c.seen[t.ID] = true
		if !terminal(t.Status) {
			c.live++
		}
	}
	return c, nil
}
func writeJSON(path string, x any) error {
	b, err := json.Marshal(x)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".capramp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.Write(append(b, '\n'))
	if err = errors.Join(werr, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

type fixture struct {
	Model, Fault  string
	Seconds, Wall int
}

func (o options) tenant(i int) int {
	if o.heavy == 0 {
		return i % o.tenants
	}
	n := ((i + 1) * o.heavy) / 100
	if n > i*o.heavy/100 {
		return 0
	}
	return 1 + (i-n)%(o.tenants-1)
}

// Per-index sampling is independent of timing, dropped sends and reply order.
func mix(x uint64) uint64 {
	x += 0x9e3779b97f4a7c15
	x = (x ^ (x >> 30)) * 0xbf58476d1ce4e5b9
	x = (x ^ (x >> 27)) * 0x94d049bb133111eb
	return x ^ (x >> 31)
}
func (o options) fixture(i int) fixture {
	f := fixture{Model: o.model, Seconds: o.seconds, Wall: o.wall, Fault: o.faults}
	v := mix(o.seed + uint64(i))
	if f.Model == "mixed" {
		f.Model = models[i%len(models)]
	}
	if f.Seconds == 0 {
		f.Seconds = 15 + 5*int((v>>12)%4)
	}
	if f.Wall < 0 {
		lo, span := 50, 136
		switch f.Model {
		case "seedance-2.5":
			lo, span = 75, 146
		case "happywan":
			lo, span = 30, 71
		}
		if v%10 == 0 {
			lo, span = 300, 301
		}
		f.Wall = lo + int((v>>20)%uint64(span))
		switch i {
		case 0:
			f.Wall = 30
		case 1:
			f.Wall = 600
		}
	}
	if f.Fault == "soak" {
		f.Fault = "mixed"
		if i == 0 {
			f.Fault = "timeout"
		}
	}
	// Keep deterministic failover in the long soak without exhausting the single
	// backup account's wallet or using unrealistic unlimited polling.
	position := i % 37
	if f.Fault == "sparse" {
		position = i % 211
		f.Fault = "mixed"
	}
	if f.Fault == "mixed" {
		switch position {
		case 3:
			f.Fault = "429"
		case 9:
			f.Fault = "stc-reject"
		case 15:
			f.Fault = "pok-reject"
		case 22:
			f.Fault = "fail"
		case 28:
			f.Fault = "both"
		default:
			f.Fault = "off"
		}
	}
	return f
}
func (f fixture) body() []byte {
	prompt := "容量实验，本地模拟。"
	if f.Wall > 0 {
		prompt = "[wall=" + strconv.Itoa(f.Wall) + "]" + prompt
	}
	switch f.Fault {
	case "off":
	case "both":
		prompt = "[stc-reject][pok-reject]" + prompt
	default:
		prompt = "[" + f.Fault + "]" + prompt
	}
	return fmt.Appendf(nil, `{"model":%q,"prompt":%q,"resolution":"720p","duration":%d,"aspect_ratio":"16:9","route_class":"standard","references":[],"max_charge_mu":%d}`, f.Model, prompt, f.Seconds, f.Seconds*500000)
}
