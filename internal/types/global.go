// Package types 保存各二进制程序共享的应用级常量。
package types

import "time"

const (
	// AppName 是用于日志、CA 名称和 CLI 帮助中的产品名称。
	AppName = "cloudnet"
	// Version 是当前构建系列。
	Version = "m0"
)

// 二进制程序与命令名称。各二进制程序有意保持独立。
const (
	BinaryMgr      = "cloudnet-mgr"
	BinaryProxy    = "cloudnet-proxy"
	BinaryEndpoint = "cloudnet-endpoint"
)

// 二进制根命令下使用的命令名称。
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

// 配置和帧中使用的网络与传输名称。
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

// 节点角色与密钥包角色。
const (
	RoleProxy    = "proxy"
	RoleEndpoint = "endpoint"
	RoleEmbed    = "embed"
)

// 默认监听和拨号地址。这些是开发默认值；生产
// 部署应设置明确的值。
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

// 仅用于开发的标志和路径默认值。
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

// WebSocket 传输相关取值。
const (
	WSPath        = "/cloudnet"
	WSSubprotocol = "cloudnet"

	ConfigProbeIntervalSecond     = "probe_interval_second"
	ConfigPathProbeIntervalSecond = "path_probe_interval_second"
	ConfigDrainDefaultSecond      = "drain_default_second"
)

// endpoint 演示使用的默认服务目标。
const (
	DefaultForwardNode uint32 = 2
	DefaultForwardPort uint16 = 9000
)
