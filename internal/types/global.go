// Package types 保存各二进制程序共享的应用级常量。
package types

import (
	"fmt"
	"time"
)

const (
	// AppName 是用于日志、CA 名称和 CLI 帮助中的产品名称。
	AppName = "cloudnet"
	// Version 是当前构建系列。
	Version = "m0"
)

// 二进制程序与命令名称。各二进制程序有意保持独立。
const (
	BinaryMgr   = "cloudnet-mgr"
	BinaryProxy = "cloudnet-proxy"
)

// 二进制根命令下使用的命令名称。
const (
	CommandCtl     = "ctl"
	CommandEcho    = "echo"
	CommandJoin    = "join"
	CommandPKI     = "pki"
	CommandRenew   = "renew"
	CommandVersion = "version"

	CommandNodes      = "nodes"
	CommandTopology   = "topology"
	CommandSessions   = "sessions"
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
	RoleProxy = "proxy"
	RoleEmbed = "embed"

	NodeTypeMgr   = "mgr"
	NodeTypeProxy = "proxy"
	NodeTypeEmbed = "embed"

	ServiceHTTP = "http"

	AccessIn   = "in"
	AccessOut  = "out"
	AccessBoth = "both"
)

// 默认监听和拨号地址。这些是开发默认值；生产
// 部署应设置明确的值。
const (
	DefaultMgrListen   = "127.0.0.1:8443"
	DefaultMgrURL      = "http://127.0.0.1:8443"
	DefaultProxyListen = "127.0.0.1:4433"
	DefaultEchoListen  = "127.0.0.1:9000"
	DefaultNTPInterval = time.Minute
	DefaultRouteTTL    = 10 * time.Second
	DefaultCRLRefresh  = time.Hour
	DefaultHTTPTimeout = 30 * time.Second
)

// 仅用于开发的标志和路径默认值。
const (
	DefaultAdminToken    = "admin"
	DefaultIssuedNode    = "proxy-300"
	DefaultProxyNodeName = "proxy-300"
	DefaultStateDir      = "./var/mgr"
	DefaultPrefix        = "/cloudnet"
	DefaultDemoCAName    = "cloudnet-demo"
)

// 节点数字 ID 的约定区间。每类进程启动时校验自己落在对应区间：
// embed 1-299、proxy 300-399、mgr 400-499。
// 0 保留为“未配置”，因此 embed 从 1 开始。
const (
	NodeIDEmbedMin uint32 = 1
	NodeIDEmbedMax uint32 = 299
	NodeIDProxyMin uint32 = 300
	NodeIDProxyMax uint32 = 399
	NodeIDMgrMin   uint32 = 400
	NodeIDMgrMax   uint32 = 499
)

// NodeIDRange 返回某类节点的数字 ID 闭区间。
func NodeIDRange(nodeType string) (min, max uint32, ok bool) {
	switch nodeType {
	case NodeTypeProxy:
		return NodeIDProxyMin, NodeIDProxyMax, true
	case NodeTypeEmbed:
		return NodeIDEmbedMin, NodeIDEmbedMax, true
	case NodeTypeMgr:
		return NodeIDMgrMin, NodeIDMgrMax, true
	default:
		return 0, 0, false
	}
}

// ValidateNodeID 检查节点 ID 是否落在该类型约定区间内。
func ValidateNodeID(nodeType string, id uint32) error {
	min, max, ok := NodeIDRange(nodeType)
	if !ok {
		return fmt.Errorf("unknown node type %q", nodeType)
	}
	if id < min || id > max {
		return fmt.Errorf("%s nodeID %d outside reserved range %d-%d", nodeType, id, min, max)
	}
	return nil
}

// WebSocket 传输相关取值。
const (
	WSPath           = "/cloudnet"
	WSSubprotocol    = "cloudnet"
	WSMuxSubprotocol = "cloudnet-mux"

	ConfigProbeIntervalSecond     = "probe_interval_second"
	ConfigPathProbeIntervalSecond = "path_probe_interval_second"
	ConfigDrainDefaultSecond      = "drain_default_second"
)
