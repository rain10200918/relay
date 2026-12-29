package channel

import (
	"errors"
	"relay/internal/config"
	"relay/internal/provider"
	"relay/internal/provider/pokoo"
	"relay/internal/provider/starcreate"
	"strconv"
)

func Station(s config.Station) (provider.Client, error) {
	if !s.Valid() {
		return nil, errors.New("invalid lab station")
	}
	if s.Adapter() == "pokoo" {
		return pokoo.New("http://127.0.0.1:"+strconv.Itoa(s.Port)+"/v1", s.Key)
	}
	return starcreate.New("http://127.0.0.1:"+strconv.Itoa(s.Port)+"/api/open/v1", s.Key, nil, true)
}
