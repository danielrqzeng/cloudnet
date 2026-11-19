// Package embed is the Go SDK for CloudNet applications.
//
// The SDK is a library, not a standalone network node. It talks to a local
// endpoint agent over a Unix-domain control socket for leases/listeners, and
// opens data streams through a local proxy ingress:
//
//	node, _ := embed.New(embed.Config{
//	    NodeID:        1,
//	    ProxyIngress:  "127.0.0.1:17000",
//	    ControlSocket: "/run/cloudnet/endpoint.sock",
//	})
//
//	ln, _ := node.Listen(ctx, "tcp", "127.0.0.1:0") // endpoint control API
//	conn, _ := node.Dial(ctx, 2, 9000)              // raw overlay stream
//	sess, _ := node.DialSession(ctx, 2, 9000, []string{"127.0.0.1:17000"})
//
// The control protocol is HTTP/1.1 + JSON over UDS, documented in
// docs/control-api.md, so non-Go SDKs can use the same endpoint agent.
package embed
