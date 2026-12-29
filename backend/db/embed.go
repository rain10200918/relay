// Package db embeds the unchanged database contract and the approved local fixture.
package db

import "embed"

//go:embed *.sql catalog.json poll_budget.lua
var Files embed.FS

func Asset(name string) []byte {
	b, err := Files.ReadFile(name)
	if err != nil {
		panic(err)
	}
	return b
}
