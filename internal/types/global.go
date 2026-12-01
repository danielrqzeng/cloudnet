// Package types holds application-wide constants shared by the binaries.
package types

import "time"

const (
	// AppName is the product name used in logs, CA names and CLI help.
	AppName = "cloudnet"
	// Version is the current build series.
	Version = "m0"
)

// Binary and command names. The binaries are intentionally separate.
const (
	BinaryMgr      = "cloudnet-mgr"
	BinaryProxy    = "cloudnet-proxy"
	BinaryEndpoint = "cloudnet-endpoint"
)

// Command names used below the binary root.
const (
	CommandCtl           = "ctl"
	CommandEcho          = "echo"
	CommandEtcdBootstrap = "etcd-bootstrap"
	CommandJoin          = "join"
	CommandPKI           = "pki"
	CommandRenew         = "renew"
	CommandSessionKey    = "session-key"
	CommandVersion       = "version"

	CommandNodes      = "nodes"
	CommandTopology   = "topology"
	CommandSessions   = "sessions"
	CommandKeys       = "keys"
	CommandList       = "list"
	CommandAdd        = "add"
	CommandRevoke     = "revoke"
	CommandConfig     = "config"
	CommandGet        = "get"
	CommandSet        = "set"
	CommandIssueToken = "issue-token"
	CommandCRL        = "crl"
)

// Network and transport names used in configuration and frames.
const (
	NetworkTCP  = "tcp"
	NetworkUDP  = "udp"
	NetworkUnix = "unix"

	TransportQUIC = "quic"
	TransportTCP  = "tcp"
	TransportWS   = "ws"
	TransportBoth = "both"
	TransportAll  = "all"
)

// Node roles and key-bundle roles.
const (
	RoleProxy    = "proxy"
	RoleEndpoint = "endpoint"
	RoleEmbed    = "embed"
)

// Default listen and dial addresses. These are development defaults; production
// deployments should set explicit values.
const (
	DefaultMgrListen      = "127.0.0.1:8443"
	DefaultMgrURL         = "http://127.0.0.1:8443"
	DefaultProxyListen    = "127.0.0.1:4433"
	DefaultProxyIngress   = "127.0.0.1:17000"
	DefaultEndpointListen = "127.0.0.1:18080"
	DefaultEndpointSocket = "/tmp/cloudnet-endpoint.sock"
	DefaultEchoListen     = "127.0.0.1:9000"
	DefaultEtcdEndpoint   = "127.0.0.1:2379"
	DefaultNTPInterval    = time.Minute
	DefaultRouteTTL       = 10 * time.Second
	DefaultCRLRefresh     = time.Hour
	DefaultHTTPTimeout    = 30 * time.Second
)

// Defaults for development-only flags and paths.
const (
	DefaultAdminToken     = "admin"
	DefaultIssuedNode     = "proxy-1"
	DefaultProxyNodeName  = "proxy-1"
	DefaultStateDir       = "./var/mgr"
	DefaultSessionDB      = "./var/mgr/sessions.db"
	DefaultSessionKeyFile = "./var/mgr/session-keys.json"
	DefaultPrefix         = "/cloudnet"
	DefaultDemoCAName     = "cloudnet-demo"
)

// WebSocket transport values.
const (
	WSPath        = "/cloudnet"
	WSSubprotocol = "cloudnet"

	ConfigProbeIntervalSecond     = "probe_interval_second"
	ConfigPathProbeIntervalSecond = "path_probe_interval_second"
)

// Default service target for endpoint demos.
const (
	DefaultForwardNode uint32 = 2
	DefaultForwardPort uint16 = 9000
)
