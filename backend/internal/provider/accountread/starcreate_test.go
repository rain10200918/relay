package accountread

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"relay/internal/provider/publicstatus"
)

type starCatalog struct{ err error }

func (c starCatalog) Read(_ context.Context, provider string) (publicstatus.Report, error) {
	if provider != "starcreate" {
		return publicstatus.Report{}, errors.New("wrong provider")
	}
	return publicstatus.Report{
		Warning: "仅目录",
		Items: []publicstatus.Item{{
			ID: "SEEDANCE_26_V3", Status: "unknown",
			Prices: []publicstatus.Price{{Amount: 55, Unit: "豆 / 次"}},
		}},
	}, c.err
}

type starTransport func(*http.Request) (*http.Response, error)

func (rt starTransport) RoundTrip(r *http.Request) (*http.Response, error) { return rt(r) }

func TestStarcreateReadOnly(t *testing.T) {
	const key = "offline-star-test-key"
	for _, tc := range []struct {
		name         string
		status       int
		body         string
		catalogError error
		wantAmount   string
	}{
		{"numeric zero", 200, `{"balanceBeans":0}`, nil, "0"},
		{"exact", 200, `{"balanceBeans":12345678901234.567890,"token":"offline-star-test-key"}`, nil, "12345678901234.567890"},
		{"balance only", 200, `{"balanceBeans":"2.500"}`, publicstatus.ErrRead, "2.500"},
		{"missing", 200, `{}`, nil, ""},
		{"null", 200, `{"balanceBeans":null}`, nil, ""},
		{"invalid", 200, `{"balanceBeans":"not-a-number"}`, nil, ""},
		{"negative", 200, `{"balanceBeans":-1}`, nil, ""},
		{"malformed", 200, `<html>login</html>`, nil, ""},
		{"auth error", 401, `{"message":"offline-star-test-key","balanceBeans":10}`, nil, ""},
		{"rate limited", 429, `{}`, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &Client{public: starCatalog{tc.catalogError}, http: &http.Client{
				Transport: starTransport(func(r *http.Request) (*http.Response, error) {
					calls++
					if r.Method != http.MethodGet || r.URL.String() != "https://starcreateai.com/api/open/v1/account" ||
						r.Header.Get("Authorization") != "Bearer "+key || r.Body != nil {
						t.Fatal("unexpected outbound request")
					}
					return &http.Response{
						StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)),
						Header: http.Header{"Retry-After": {"90"}},
					}, nil
				}),
			}}
			start := time.Now()
			got := client.Read(t.Context(), "starcreate", key)
			if calls != 1 || got.Authenticated != (tc.wantAmount != "") || (len(got.Errors) > 0) != (tc.wantAmount == "" || tc.catalogError != nil) {
				t.Fatal("wrong account validation or read count")
			}
			if tc.status == 429 && got.RetryAt.Before(start.Add(90*time.Second)) {
				t.Fatal("lost account cooldown")
			}
			if got.Authenticated {
				if got.Balance == nil || *got.Balance != (Balance{Amount: tc.wantAmount, Unit: "豆"}) {
					t.Fatal("balance was rounded or mislabelled")
				}
			} else if got.Balance != nil {
				t.Fatal("failed account read must not invent a balance")
			}
			if tc.catalogError == nil {
				if got.CatalogSource != "public" || len(got.Items) != 1 || got.Items[0].Status != "unknown" ||
					len(got.Items[0].Prices) != 1 || got.Items[0].Prices[0].Amount != 55 {
					t.Fatal("lost public model, price or health provenance")
				}
			} else if got.CatalogSource != "" || len(got.Items) != 0 {
				t.Fatal("failed public read must not return a catalogue")
			}
			data, err := json.Marshal(got)
			if err != nil || strings.Contains(string(data), key) {
				t.Fatal("unsafe account response")
			}
		})
	}
}
