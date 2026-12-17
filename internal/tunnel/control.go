package tunnel

import "encoding/json"

// 控制面操作名。
const (
	ControlListen  = "LISTEN"
	ControlRenew   = "RENEW"
	ControlRelease = "RELEASE"
	ControlConnect = "CONNECT"
)

// 控制面错误码。
const (
	ControlErrInvalidRequest     = "invalid_request"
	ControlErrCapabilityNotFound = "capability_not_found"
	ControlErrDirection          = "direction_not_allowed"
	ControlErrProtocol           = "protocol_mismatch"
	ControlErrPortNotAllowed     = "port_not_allowed"
	ControlErrPortInUse          = "port_in_use"
	ControlErrLeaseNotFound      = "lease_not_found"
	ControlErrPermission         = "permission_denied"
	ControlErrTargetInvalid      = "target_invalid"
	ControlErrResource           = "resource_exhausted"
	ControlErrDraining           = "draining"
)

// ControlRequest 是 embed 发给 endpoint 的控制请求。
// 它承载在 TypeControl 帧的 Payload 中，使用 JSON 编码。
type ControlRequest struct {
	// Version 是控制协议版本，当前为 1。
	Version int `json:"v"`
	// Op 是 LISTEN、RENEW、RELEASE 或 CONNECT。
	Op string `json:"op"`
	// RequestID 由 embed 生成，用于匹配响应。
	RequestID string `json:"request_id"`
	// CapabilityID 引用 externalTraffic 中的 id。
	CapabilityID string `json:"capability_id,omitempty"`
	// Protocol 是 tcp、udp 或 http。
	Protocol string `json:"protocol,omitempty"`
	// Port 是 LISTEN 请求的本地端口；0 表示由 endpoint 选择。
	Port uint16 `json:"port,omitempty"`
	// LeaseID 是 RENEW/RELEASE 要操作的租约。
	LeaseID string `json:"lease_id,omitempty"`
	// Target 是 CONNECT 的远端目标，必须是 IP:port。
	Target string `json:"target,omitempty"`
	// SourcePort 是 CONNECT 的本地源端口；0 表示由 endpoint 选择。
	SourcePort uint16 `json:"source_port,omitempty"`
	// TTL 是 LISTEN 请求的租约秒数；0 表示使用 endpoint 默认值。
	TTL int `json:"ttl,omitempty"`
	// CreatedAt 是会话创建时刻的 Unix 秒数；旧客户端可能缺省为 0。
	CreatedAt int64 `json:"created_at,omitempty"`
}

// ControlResponse 是 endpoint 返回的控制响应。
type ControlResponse struct {
	// Version 是控制协议版本。
	Version int `json:"v"`
	// RequestID 对应请求中的 RequestID。
	RequestID string `json:"request_id"`
	// OK 表示操作是否成功。
	OK bool `json:"ok"`
	// Code 是失败时的机器可读错误码。
	Code string `json:"code,omitempty"`
	// Error 是失败时的可读错误信息。
	Error string `json:"error,omitempty"`
	// LeaseID 是 LISTEN/RENEW/RELEASE 的租约标识。
	LeaseID string `json:"lease_id,omitempty"`
	// Port 是实际绑定的本地端口。
	Port uint16 `json:"port,omitempty"`
	// BoundAddr 是实际绑定的本地地址。
	BoundAddr string `json:"bound_addr,omitempty"`
	// ExpiresIn 是租约剩余秒数。
	ExpiresIn int `json:"expires_in,omitempty"`
	// RenewAfter 是建议的下一次续租间隔秒数。
	RenewAfter int `json:"renew_after,omitempty"`
}

// IngressMeta 是 endpoint 打开 FlagIngress 流时携带的元数据。
// 远端地址只用于日志和审计，不参与路由。
type IngressMeta struct {
	// LeaseID 是 endpoint 上的租约标识。
	LeaseID string `json:"lease_id"`
	// CapabilityID 是 externalTraffic 中的能力 id。
	CapabilityID string `json:"capability_id"`
	// Protocol 是实际入站协议：tcp、udp 或 http。
	Protocol string `json:"protocol"`
	// Remote 是入站客户端地址。
	Remote string `json:"remote,omitempty"`
	// CreatedAt 是入站连接被接受时刻的 Unix 秒数；旧版本缺省为 0。
	CreatedAt int64 `json:"created_at,omitempty"`
}

// EncodeControl 把控制请求或响应编码为 JSON。
func EncodeControl(v any) ([]byte, error) {
	return json.Marshal(v)
}

// DecodeControl 从 JSON 解码控制请求或响应。
func DecodeControl(b []byte, v any) error {
	return json.Unmarshal(b, v)
}
