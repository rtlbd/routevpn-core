// Package vpn is the customer-facing side of VPN access: Connect places a
// device on a node (through the scheduler and IPAM) and records the desired
// peer, which the worker then provisions on the node; Disconnect, connection
// lookups and the server list complete it. Client configuration is rendered
// here from deployment-wide ClientSettings and the node's engine (config.go).
// Client private keys never reach the Core (ADR-0007).
//
// Design: docs/modules/vpn-provisioning.md
package vpn
