// Package provider defines the channel boundary. Building a request is pure;
// only Submit may send the already frozen bytes to the upstream channel.
package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
)

type Request struct {
	Media, Model, RequestID, Prompt, Resolution, Aspect string
	Duration                                            int
	Images, Videos, Audios                              []string
}

// Result represents upstream observations. Beans alone never proves final settlement.
type Result struct {
	Status, ID, URL, Code, Beans string
	URLs                         []string
	RetryAfter                   int
}

// ReadyWatcher is an opt-in capability. A ready notification conveys no
// financial or completion evidence. The original client must verify the ID.
type ReadyWatcher interface {
	WatchReady(ctx context.Context, opened func(), emit func(string)) error
}

type Client interface {
	Catalog(context.Context) ([]json.RawMessage, error)
	Build(Request) ([]byte, error)
	Submit(context.Context, string, []byte) (Result, error)
	PollFor(context.Context, string, string, string, int) (Result, error)
	Download(context.Context, string) (io.ReadCloser, error)
}

// Registry is assembled once before workers start. An unknown adapter must not fall back.
type Registry map[string]Client

func (r Registry) Resolve(adapter string) (Client, error) {
	c, ok := r[adapter]
	if !ok || c == nil {
		return nil, fmt.Errorf("channel adapter %q is not registered", adapter)
	}
	return c, nil
}
