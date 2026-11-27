// Command nodegw runs the RouteVPN node gateway: the mutual-TLS gRPC
// endpoint RouteVPN Agents dial for enrolment, certificate renewal and
// heartbeats.
//
// Usage:
//
//	nodegw [run]        run the gateway (configured via environment variables)
//	nodegw healthcheck  probe the local ops listener's /readyz (container health checks)
//	nodegw version      print build information as JSON
package main

import (
	"os"

	"github.com/rtlbd/routevpn-core/internal/app/nodegw"
	"github.com/rtlbd/routevpn-core/internal/platform/bootstrap"
	"github.com/rtlbd/routevpn-core/internal/platform/config"
)

func main() {
	os.Exit(bootstrap.Main(os.Args[1:], nodegw.ServiceName, config.ComponentNodeGateway, nodegw.Run))
}
