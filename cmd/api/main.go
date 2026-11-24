// Command api runs the RouteVPN Core REST API.
//
// Usage:
//
//	api [run]        run the server (configured via environment variables)
//	api healthcheck  probe the local ops listener's /readyz (container health checks)
//	api version      print build information as JSON
package main

import (
	"os"

	"github.com/routetechnologies/routevpn-core/internal/app/api"
	"github.com/routetechnologies/routevpn-core/internal/platform/bootstrap"
	"github.com/routetechnologies/routevpn-core/internal/platform/config"
)

func main() {
	os.Exit(bootstrap.Main(os.Args[1:], api.ServiceName, config.ComponentAPI, api.Run))
}
