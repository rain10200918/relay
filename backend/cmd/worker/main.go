package main

import (
	"relay/internal/bootstrap"
	"relay/internal/bootstrap/worker"
)

func main() { bootstrap.Main("worker", 12, worker.Start) }
