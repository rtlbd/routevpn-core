// Command worker runs the RouteVPN background job worker.
//
// Usage:
//
//	worker [run]        run the worker (configured via environment variables)
//	worker healthcheck  probe the local ops listener's /readyz (container health checks)
//	worker version      print build information as JSON
package main

import (
	"os"

	"github.com/routetechnologies/routevpn-core/internal/app/worker"
	"github.com/routetechnologies/routevpn-core/internal/platform/bootstrap"
	"github.com/routetechnologies/routevpn-core/internal/platform/config"
)

func main() {
	os.Exit(bootstrap.Main(os.Args[1:], worker.ServiceName, config.ComponentWorker, worker.Run))
}
