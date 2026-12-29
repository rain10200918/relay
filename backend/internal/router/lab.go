package router

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strings"
)

// LabMux restricts the local multi-tenant environment to API calls. It does
// not issue a default browser cookie or allow a cookie to override a bearer.
type LabMux struct {
	Public  http.Handler
	clients map[[32]byte]labBinding
}

type labBinding struct {
	handler http.Handler
	active  func(context.Context) (bool, error)
}

func (m *LabMux) Bind(key string, h http.Handler, active func(context.Context) (bool, error)) {
	if m.clients == nil {
		m.clients = make(map[[32]byte]labBinding)
	}
	m.clients[sha256.Sum256([]byte(key))] = labBinding{h, active}
}

func (m *LabMux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/healthz" || strings.HasPrefix(r.URL.Path, "/objects/"):
		// Signature validation remains mandatory at the media gateway.
		m.Public.ServeHTTP(w, r)
		return
	case !strings.HasPrefix(r.URL.Path, "/v1/"):
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	auth := r.Header.Values("Authorization")
	if len(auth) == 1 && strings.HasPrefix(auth[0], "Bearer ") {
		token := strings.TrimPrefix(auth[0], "Bearer ")
		if b, ok := m.clients[sha256.Sum256([]byte(token))]; ok && token != "" {
			enabled, err := b.active(r.Context())
			if err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			if enabled {
				b.handler.ServeHTTP(w, r)
				return
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusUnauthorized)
	_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"请使用有效的访问密钥"}}`))
}
