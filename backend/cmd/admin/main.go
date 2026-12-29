package main

import (
	"relay/internal/bootstrap"
	"relay/internal/bootstrap/admin"
)

func main() { bootstrap.Main("admin", 6, admin.Start) }
