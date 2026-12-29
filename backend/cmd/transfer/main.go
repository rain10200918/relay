package main

import (
	"relay/internal/bootstrap"
	"relay/internal/bootstrap/transfer"
)

func main() { bootstrap.Main("transfer", 10, transfer.Start) }
