package app

import (
	_ "database/sql" // want `archaxiom: local database import "database/sql" violates docs/architecture.md`
	"net"
)

func startBadListener() {
	_, _ = net.Listen("tcp", "127.0.0.1:0") // want `archaxiom: net.Listen in "jijm/internal/app" violates docs/architecture.md`
}
