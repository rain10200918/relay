package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Lab belongs exclusively to the dedicated loopback cluster. No real
// upstream address is accepted. Secret material lives in private runtime files.
type LabCredential struct {
	Events bool   `json:"events,omitempty"`
	Alias  string `json:"alias"`
	Key    string `json:"key"`
	Wallet string `json:"wallet,omitempty"`
}

func (s Station) Credentials() []LabCredential {
	first := LabCredential{Events: s.Events, Alias: "K-" + strings.TrimPrefix(strings.TrimPrefix(s.Code, "STC-"), "POK-"), Key: s.Key, Wallet: "shared"}
	return append([]LabCredential{first}, s.Extra...)
}

type Station struct {
	Events bool            `json:"events,omitempty"`
	Extra  []LabCredential `json:"extra,omitempty"`
	Code   string          `json:"code"`
	Key    string          `json:"key"`
	Port   int             `json:"port"`
	Limit  int             `json:"limit"`
	Second float64         `json:"second"`
	Fixed  float64         `json:"fixed"`
}
type LabTenant struct {
	Name string `json:"name"`
	Key  string `json:"key"`
}
type Lab struct {
	Adaptive bool        `json:"adaptive,omitempty"`
	Policy   string      `json:"policy,omitempty"`
	Stations []Station   `json:"stations"`
	Tenants  []LabTenant `json:"tenants"`
}

var aliasCode = regexp.MustCompile("^[a-zA-Z0-9_-]{1,48}$")
var labCode = regexp.MustCompile("^STC-[0-9]{2}$")
var labKey = regexp.MustCompile("^[a-f0-9]{64}$")

func (s Station) Adapter() string {
	if s.Code == "POK-02" {
		return "pokoo"
	}
	if labCode.MatchString(s.Code) {
		return "starcreate"
	}
	return ""
}

func (s Station) Valid() bool {
	return (labCode.MatchString(s.Code) || (s.Adapter() == "pokoo" && !s.Events && len(s.Extra) == 0)) && labKey.MatchString(s.Key) && s.Port >= 1024 && s.Port <= 65535 && s.Limit >= 1 && s.Limit <= 10000 && (s.Second > 0 || (s.Adapter() == "pokoo" && s.Second == 0)) && s.Fixed > 0
}

func LoadLab(root string) (*Lab, error) {
	if os.Getenv("RELAY_MULTI_LAB") != "1" {
		return nil, nil
	}
	raw, err := os.ReadFile(filepath.Join(root, "lab.json"))
	if err != nil {
		return nil, err
	}
	var l Lab
	bad := errors.New("invalid isolated multi-site lab configuration")
	if json.Unmarshal(raw, &l) != nil || len(l.Tenants) < 2 || len(l.Stations) == 0 {
		return nil, bad
	}
	if l.Adaptive && l.Policy == "" {
		l.Policy = DefaultDispatchPolicy
	}
	switch l.Policy {
	case "", "cost", "speed", "balanced":
	default:
		return nil, bad
	}
	names := map[string]bool{}
	keys := map[string]bool{}
	ports := map[int]bool{}
	for _, t := range l.Tenants {
		if t.Name == "" || !labKey.MatchString(t.Key) || names[t.Name] || keys[t.Key] {
			return nil, bad
		}
		names[t.Name], keys[t.Key] = true, true
	}
	for _, s := range l.Stations {
		if !s.Valid() || names[s.Code] || ports[s.Port] || keys[s.Key] {
			return nil, bad
		}
		names[s.Code], keys[s.Key], ports[s.Port] = true, true, true
		if (s.Events || len(s.Extra) > 0 || s.Adapter() == "pokoo") && !l.Adaptive {
			return nil, bad
		}
		aliases := map[string]bool{s.Credentials()[0].Alias: true}
		for _, k := range s.Extra {
			if !aliasCode.MatchString(k.Alias) || aliases[k.Alias] || !labKey.MatchString(k.Key) || keys[k.Key] || (k.Wallet != "shared" && k.Wallet != "dedicated") {
				return nil, bad
			}
			keys[k.Key], aliases[k.Alias] = true, true
		}
	}
	return &l, nil
}
