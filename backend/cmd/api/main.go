package main

import (
	"relay/internal/bootstrap"
	"relay/internal/bootstrap/api"
)

func main() { bootstrap.Main("api", 20, api.Start) }
