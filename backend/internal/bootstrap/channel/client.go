package channel

import (
	"relay/internal/config"
	"relay/internal/pokoodata"
	"relay/internal/provider"
	"relay/internal/provider/pokoo"
	"relay/internal/provider/starcreate"
)

// Local registers only the loopback transport. Resolve by the adapter stored
// in the channel record, not by a user-supplied address or model ID.
func Local(adapter string, ports config.Topology) (provider.Client, error) {
	if adapter == "pokoo" {
		return pokoo.New("http://"+ports.Mock+"/v1", pokoodata.LocalKey())
	}
	stc, err := starcreate.New("http://"+ports.Mock+"/api/open/v1", "local-upstream", nil, true)
	if err != nil {
		return nil, err
	}
	return provider.Registry{"starcreate": stc}.Resolve(adapter)
}
