package mgr

import (
	"context"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/configstore"
	"github.com/danielrqzeng/cloudnet/internal/controlredis"
	"github.com/danielrqzeng/cloudnet/internal/controlstore"
	"github.com/danielrqzeng/cloudnet/internal/drain"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/registry"
	"github.com/danielrqzeng/cloudnet/internal/sessiontelemetry"
)

// Server 是 CloudNet 管理平面：一个位于注册表之上的小型 HTTP API，
// 外加证书签发。它不在注册路径或数据路径中。
type Server struct {
	store          registry.Registry
	adminToken     string
	ca             *pki.CA
	tokens         pki.JoinTokens
	config         *config.Store
	topologyKV     configstore.KV
	topologyPrefix string
	drainKV        configstore.KV
	drainPrefix    string
	trafficKV      configstore.KV
	trafficPrefix  string
	statKV         configstore.KV
	statPrefix     string
	revocations    pki.Revocations
	ready          func(context.Context) error
	telemetryStore *sessiontelemetry.Store
	started        time.Time
	auth           *LoginSessionStore
	trustedProxies []*net.IPNet
	now            func() time.Time
	testBypassAuth bool
	control        *controlstore.Store
	controlRedis   controlredis.Store
	controlURL     string
	controlSync    time.Duration
	controlDrainMu sync.Mutex
	controlDrains  map[uint32]drain.State
	notifyMu       sync.Mutex
	nodeNotifier   func(uint32, string)
}

// NewServer 根据其依赖项创建一个管理服务器。
func NewServer(store registry.Registry, adminToken string, ca *pki.CA, tokens pki.JoinTokens) *Server {
	s := &Server{
		store:      store,
		adminToken: adminToken,
		ca:         ca,
		tokens:     tokens,
		started:    time.Now(),
		now:        time.Now,
	}
	s.auth = newAuthManager(mustDefaultAccounts(), sessionTTL)
	return s
}

func mustDefaultAccounts() []Account {
	accounts, err := defaultAccounts()
	if err != nil {
		panic(err)
	}
	return accounts
}

// SetConfig 挂载动态配置存储。
func (s *Server) SetConfig(store *config.Store) { s.config = store }

// SetRevocations 挂载证书吊销存储。
func (s *Server) SetRevocations(r pki.Revocations) { s.revocations = r }

// SetTopology 挂载拓扑边存储。prefix 是 CloudNet 的键前缀，
// 边本身位于 {prefix}/topology/matrix/{from}/{to}。
func (s *Server) SetTopology(kv configstore.KV, prefix string) {
	s.topologyKV = kv
	s.topologyPrefix = strings.TrimRight(prefix, "/")
}

// SetReady 安装 /cloudnet/system/readyz 使用的就绪检查。
func (s *Server) SetReady(fn func(context.Context) error) { s.ready = fn }

// Handler 返回管理 HTTP 处理器。
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /cloudnet/system/healthz", s.healthz)
	mux.HandleFunc("GET /cloudnet/system/readyz", s.readyz)
	mux.HandleFunc("GET /cloudnet/mgr/login", s.loginUI)
	mux.HandleFunc("GET /cloudnet/mgr/assets/api.js", s.apiJSAsset)
	mux.HandleFunc("GET /cloudnet/mgr/assets/topology.js", s.topologyAsset)
	mux.HandleFunc("GET /cloudnet/mgr/assets/traffic.js", s.trafficAsset)
	mux.HandleFunc("GET /cloudnet/mgr/assets/sessions.js", s.sessionsAsset)
	mux.HandleFunc("GET /cloudnet/mgr/assets/", http.NotFound)
	mux.HandleFunc("GET /cloudnet/mgr", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/cloudnet/mgr/", http.StatusFound)
	})

	mux.HandleFunc("GET /cloudnet/mgr/{$}", s.pageAuth(s.ui))
	mux.HandleFunc("GET /cloudnet/mgr/config", s.pageAuth(s.configUI))
	mux.HandleFunc("GET /cloudnet/mgr/nodes", s.pageAuth(s.nodesUI))
	mux.HandleFunc("GET /cloudnet/mgr/sessions", s.pageAuth(s.sessionsUI))
	mux.HandleFunc("GET /cloudnet/mgr/topology", s.pageAuth(s.topologyUI))
	mux.HandleFunc("GET /cloudnet/mgr/traffic", s.pageAuth(s.trafficUI))

	// mgr 用户 API：全部 POST，请求与响应均使用统一 JSON 信封。
	api := "/cloudnet/mgr/api/v1/"
	mux.HandleFunc("POST "+api+"auth/login", s.login)
	mux.HandleFunc("POST "+api+"auth/logout", s.apiAuth(s.logout))
	mux.HandleFunc("POST "+api+"auth/me", s.apiAuth(s.me))
	mux.HandleFunc("POST "+api+"nodes/list", s.apiAuth(s.listNodes))
	mux.HandleFunc("POST "+api+"nodes/get", s.apiAuth(s.getNode))
	mux.HandleFunc("POST "+api+"nodes/update", s.requireRole(RoleAdmin, s.putNode))
	mux.HandleFunc("POST "+api+"embeds/list", s.apiAuth(s.embedsList))
	mux.HandleFunc("POST "+api+"nodes/drain", s.requireRole(RoleOperator, s.drainNode))
	mux.HandleFunc("POST "+api+"nodes/drain-status", s.apiAuth(s.getDrain))
	mux.HandleFunc("POST "+api+"nodes/undrain", s.requireRole(RoleOperator, s.undrainNode))
	mux.HandleFunc("POST "+api+"join-tokens/create", s.requireRole(RoleAdmin, s.issueToken))
	mux.HandleFunc("POST "+api+"config/get", s.requireRole(RoleAdmin, s.getConfig))
	mux.HandleFunc("POST "+api+"config/set", s.requireRole(RoleAdmin, s.putConfig))
	mux.HandleFunc("POST "+api+"config/delete", s.requireRole(RoleAdmin, s.deleteConfig))
	mux.HandleFunc("POST "+api+"topology/get", s.apiAuth(s.topology))
	mux.HandleFunc("POST "+api+"topology/markdown", s.apiAuth(s.topologyMarkdown))
	mux.HandleFunc("POST "+api+"traffic/query", s.apiAuth(s.traffic))
	mux.HandleFunc("POST "+api+"traffic/flow", s.apiAuth(s.trafficFlow))
	mux.HandleFunc("POST "+api+"sessions/stat", s.apiAuth(s.stat))
	mux.HandleFunc("POST "+api+"sessions/nodes", s.apiAuth(s.sessionNodes))
	mux.HandleFunc("POST "+api+"sessions/list", s.apiAuth(s.telemetry))
	mux.HandleFunc("POST "+api+"sessions/get", s.apiAuth(s.telemetryDetail))
	mux.HandleFunc("POST "+api+"certificates/revoke", s.requireRole(RoleAdmin, s.revoke))

	// 节点 API：全部 POST 且使用统一 JSON 信封。节点控制与上报使用节点 API Key；
	// join/renew 使用各自的一次性引导凭据，crl 公开。
	node := "/cloudnet/node/api/v1/"
	mux.HandleFunc("POST "+node+"sync", s.nodeAuth(s.nodeSync))
	mux.HandleFunc("POST "+node+"stats", s.nodeAuth(s.nodeStats))
	mux.HandleFunc("POST "+node+"session-telemetry/report", s.nodeAuth(s.reportTelemetry))
	mux.HandleFunc("POST "+node+"embeds/list", s.nodeAuth(s.embedsList))
	mux.HandleFunc("POST "+node+"proxy-peers", s.nodeAuth(s.proxyPeers))
	mux.HandleFunc("POST "+node+"join", s.join)
	mux.HandleFunc("POST "+node+"renew", s.renew)
	mux.HandleFunc("POST "+node+"crl", s.crl)
	return mux
}
