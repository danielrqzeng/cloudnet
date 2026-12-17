package appmgr

import (
	"context"
	"crypto/rand"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	clientv3 "go.etcd.io/etcd/client/v3"

	"github.com/danielrqzeng/cloudnet/internal/backend"
	"github.com/danielrqzeng/cloudnet/internal/clock"
	"github.com/danielrqzeng/cloudnet/internal/config"
	"github.com/danielrqzeng/cloudnet/internal/configfile"
	"github.com/danielrqzeng/cloudnet/internal/etcdrbac"
	"github.com/danielrqzeng/cloudnet/internal/logging"
	"github.com/danielrqzeng/cloudnet/internal/matrix"
	"github.com/danielrqzeng/cloudnet/internal/mgr"
	"github.com/danielrqzeng/cloudnet/internal/model"
	"github.com/danielrqzeng/cloudnet/internal/node"
	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/session"
	"github.com/danielrqzeng/cloudnet/internal/traffic"
	"github.com/danielrqzeng/cloudnet/internal/types"
	"github.com/spf13/viper"
)

// Run 是 cloudnet-mgr 的进程入口：
//   - 第一个参数是管理子命令时，直接分发（version/echo/ctl/pki/join/renew/etcd-bootstrap）；
//   - 否则按常驻 mgr 处理，解析配置文件后交给 runServer。
func Run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case types.CommandVersion:
			return runVersion()
		case types.CommandEcho:
			return runEcho(args[1:])
		case types.CommandCtl:
			return runCtl(args[1:])
		case types.CommandPKI:
			return runPKI(args[1:])
		case types.CommandJoin:
			return runJoin(args[1:])
		case types.CommandRenew:
			return runRenew(args[1:])
		case types.CommandEtcdBootstrap:
			return runEtcdBootstrap(args[1:])
		default:
			if !strings.HasPrefix(args[0], "-") {
				return fmt.Errorf("unknown command %q", args[0])
			}
		}
	}
	return runServer(args)
}

// runServer 解析常驻 mgr 的启动参数，加载 YAML 后进入 serve。
func runServer(args []string) error {
	fs := flag.NewFlagSet(types.BinaryMgr, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	var configFile string
	fs.StringVar(&configFile, "config", "", "YAML config file")
	fs.StringVar(&configFile, "config-file", "", "YAML config file")
	fs.StringVar(&configFile, "c", "", "YAML config file")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	if configFile == "" {
		return fmt.Errorf("--config is required")
	}
	if err := configfile.Load(configFile); err != nil {
		return err
	}
	if err := logging.InitFromViper(); err != nil {
		return fmt.Errorf("init logging: %w", err)
	}
	return serve()
}

// serve 是 mgr 的运行期主体，按以下顺序初始化：
//
//  1. 强制 NTP 对时，失败即退出；
//  2. 读取基础配置、traffic 声明，并解析唯一的管理 API 监听地址；
//  3. 加载/创建 CA，准备 join token 的签名密钥；
//  4. 初始化内存或 etcd 注册表、吊销列表和会话存储；
//  5. 配置节点注册、collector；
//  6. 启动 HTTP(S) 管理 API。
func serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 0. 时钟：NTP 是启动的必要条件，未配置或首次对时失败都必须退出。
	if _, err := clock.StartRequired(ctx, viper.GetString("ntpServer"),
		secondsOr(viper.GetInt64("ntpIntervalSecond"), types.DefaultNTPInterval)); err != nil {
		return fmt.Errorf("initial ntp sync: %w", err)
	}

	// 1. 配置与监听地址。
	access, err := accessCapabilities()
	if err != nil {
		return err
	}
	services, err := serviceCapabilities()
	if err != nil {
		return err
	}
	listen, err := mgmtListenAddr(access)
	if err != nil {
		return err
	}
	adminToken := viper.GetString("adminToken")
	if adminToken == "" {
		return fmt.Errorf("adminToken is required in the config")
	}

	// 2. CA 与 join token 密钥；未配置 joinSecret 时生成临时密钥并告警。
	ca, err := pki.LoadOrCreateCA(viper.GetString("stateDir"))
	if err != nil {
		return err
	}
	var secret []byte
	if joinSecret := viper.GetString("joinSecret"); joinSecret != "" {
		secret = []byte(joinSecret)
	} else {
		secret = make([]byte, 32)
		if _, err := rand.Read(secret); err != nil {
			return err
		}
		log.Printf("warning: ephemeral join secret; set joinSecret in the config for multi-replica mgr")
	}

	// 3. 存储：etcd 是启动必要条件，连接失败或未配置都直接退出。
	etcd := strings.TrimSpace(viper.GetString("etcd"))
	if etcd == "" {
		return fmt.Errorf("etcd is required")
	}
	endpoints := strings.Split(etcd, ",")
	be, err := backend.Open(ctx, backend.Config{
		Type:      viper.GetString("backendType"),
		Endpoints: endpoints,
		Prefix:    types.DefaultPrefix,
		CAFile:    viper.GetString("etcdCA"),
		CertFile:  viper.GetString("etcdCert"),
		KeyFile:   viper.GetString("etcdKey"),
		Username:  viper.GetString("etcdUser"),
		Password:  viper.GetString("etcdPassword"),
	})
	if err != nil {
		return fmt.Errorf("etcd: %w", err)
	}
	defer be.Close()
	if err := be.Health(ctx); err != nil {
		return fmt.Errorf("etcd: %w", err)
	}
	// etcd 专属管理能力（RBAC、token、leader 选举）只在 etcd 后端可用。
	var etcdCli *clientv3.Client
	if p, ok := be.(backend.EtcdProvider); ok {
		etcdCli = p.EtcdClient()
	}
	store := be.Registry()
	tokens := pki.JoinTokens(pki.NewTokenStore(secret))
	if etcdCli != nil {
		tokens = pki.NewEtcdTokenStore(etcdCli, types.DefaultPrefix, secret)
	}
	srv := mgr.NewServer(store, adminToken, ca, tokens, endpoints)
	var accounts []mgr.MgrAccountConfig
	if err := viper.UnmarshalKey("mgrAccounts", &accounts); err != nil {
		return fmt.Errorf("mgrAccounts: %w", err)
	}
	allowDefaults := !viper.GetBool("disableDefaultAccounts")
	if err := srv.SetAuthConfig(accounts, allowDefaults, viper.GetStringSlice("mgrTrustedProxies")); err != nil {
		return fmt.Errorf("mgr auth: %w", err)
	}
	if len(accounts) == 0 && allowDefaults {
		log.Printf("warning: using built-in mgr accounts; set mgrAccounts before production use")
	}
	srv.SetTopology(be.Config(), types.DefaultPrefix)
	srv.SetDrain(be.Config(), types.DefaultPrefix)
	srv.SetTraffic(be.Config(), types.DefaultPrefix)
	srv.SetStat(be.Config(), types.DefaultPrefix)
	sessionDB := viper.GetString("sessionDB")
	if sessionDB != "" {
		if err := os.MkdirAll(filepath.Dir(sessionDB), 0o700); err != nil {
			return err
		}
		sessionStore, err := session.OpenSQLite(sessionDB)
		if err != nil {
			return err
		}
		defer sessionStore.Close()
		srv.SetSessionStore(sessionStore)
	}
	srv.SetRevocations(pki.NewKVRevocations(be.Config(), types.DefaultPrefix))
	if tokenNode := viper.GetString("issueTokenFor"); tokenNode != "" {
		tok, err := tokens.Issue(tokenNode, nil, time.Hour)
		if err != nil {
			return err
		}
		log.Printf("join token for %s (1h): %s", tokenNode, tok)
	}

	// 3. 可选初始化：节点注册、collector。
	if viper.GetUint32("nodeID") != 0 {
		if err := types.ValidateNodeID(types.NodeTypeMgr, viper.GetUint32("nodeID")); err != nil {
			return err
		}
		reg, err := mgrRegistration(listen, access, services)
		if err != nil {
			return fmt.Errorf("node registration: %w", err)
		}
		go func() {
			if err := node.NewAgent(store, reg, 30*time.Second).Run(ctx); err != nil && ctx.Err() == nil {
				log.Printf("register: %v", err)
			}
		}()
	}
	if sessionDB != "" {
		go func() {
			ticker := time.NewTicker(time.Hour)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					_ = srv.CleanupSessions(ctx, 7*24*time.Hour)
				}
			}
		}()
	}
	srv.SetReady(be.Health)
	srv.SetConfig(config.New(be.Config(), types.DefaultPrefix))
	srv.SetSessions(be.Config(), types.DefaultPrefix)
	if etcdCli != nil {
		if viper.GetString("etcdUser") != "" {
			srv.SetNodeProvisioner(etcdProvisioner{
				cli:    etcdCli,
				prefix: types.DefaultPrefix,
			})
		}
		if viper.GetBool("collector") {
			go matrix.NewEtcdCollector(etcdCli, types.DefaultPrefix, 10*time.Second, nil).Run(ctx)
			log.Printf("matrix collector started (leader-elected)")
		}
	}

	// 5. 启动管理 API；收到 SIGINT/SIGTERM 后优雅关闭。
	httpSrv := &http.Server{
		Addr:    listen,
		Handler: srv.Handler(),
	}
	go func() {
		<-ctx.Done()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpSrv.Shutdown(shutdownCtx)
	}()
	log.Printf("mgr listening on %s", listen)
	tlsCert, tlsKey := viper.GetString("tlsCert"), viper.GetString("tlsKey")
	var serveErr error
	if tlsCert != "" || tlsKey != "" {
		if tlsCert == "" || tlsKey == "" {
			return fmt.Errorf("both tlsCert and tlsKey are required")
		}
		serveErr = httpSrv.ListenAndServeTLS(tlsCert, tlsKey)
	} else {
		serveErr = httpSrv.ListenAndServe()
	}
	if serveErr != nil && serveErr != http.ErrServerClosed {
		return serveErr
	}
	return nil
}

// etcdProvisioner 为加入节点创建独立的 etcd RBAC 用户。
type etcdProvisioner struct {
	// cli 是已认证的 etcd 客户端。
	cli *clientv3.Client
	// prefix 是 CloudNet 在 etcd 中的根前缀。
	prefix string
}

// ProvisionNode 创建每个节点专用的 etcd 凭据。
func (p etcdProvisioner) ProvisionNode(ctx context.Context, nodeID string, index uint32) (string, string, error) {
	creds, err := etcdrbac.New(p.cli, p.prefix).ProvisionNode(ctx, nodeID, index)
	if err != nil {
		return "", "", err
	}
	return creds.User, creds.Password, nil
}

// accessCapabilities 读取 cloudnet.internalTraffic；数组结构使用 UnmarshalKey。
func accessCapabilities() ([]types.AccessCapability, error) {
	var out []types.AccessCapability
	if err := viper.UnmarshalKey("cloudnet.internalTraffic", &out); err != nil {
		return nil, fmt.Errorf("parse cloudnet.internalTraffic: %w", err)
	}
	return out, nil
}

// serviceCapabilities 读取 cloudnet.externalTraffic 声明。
func serviceCapabilities() ([]types.ServiceCapability, error) {
	var out []types.ServiceCapability
	if err := viper.UnmarshalKey("cloudnet.externalTraffic", &out); err != nil {
		return nil, fmt.Errorf("parse cloudnet.externalTraffic: %w", err)
	}
	return out, nil
}

// secondsOr 将整数秒转换为时长，零或负值使用 fallback。
func secondsOr(seconds int64, fallback time.Duration) time.Duration {
	if seconds <= 0 {
		return fallback
	}
	return time.Duration(seconds) * time.Second
}

// mgmtListenAddr 从 internalTraffic 中取出唯一的管理 API 监听地址。
func mgmtListenAddr(access []types.AccessCapability) (string, error) {
	listeners, err := traffic.Listeners(access)
	if err != nil {
		return "", err
	}
	if len(listeners) != 1 || listeners[0].Protocol != types.NetworkTCP {
		return "", fmt.Errorf("cloudnet.internalTraffic must contain exactly one tcp in/both listener for the management API")
	}
	return listeners[0].Addr, nil
}

// mgrRegistration 将管理节点配置转换为 etcd 节点注册记录。
func mgrRegistration(listen string, access []types.AccessCapability, services []types.ServiceCapability) (model.NodeRegistration, error) {
	nodeID := viper.GetUint32("nodeID")
	nodeType := viper.GetString("nodeType")
	if nodeType == "" {
		nodeType = types.NodeTypeMgr
	}
	if nodeType != types.NodeTypeMgr {
		return model.NodeRegistration{}, fmt.Errorf("nodeType must be mgr for cloudnet-mgr")
	}
	nodeName := viper.GetString("nodeName")
	if nodeName == "" {
		nodeName = fmt.Sprintf("mgr-%d", nodeID)
	}
	if len(access) == 0 {
		if port, ok := mgrPortOf(listen); ok {
			access = append(access, types.AccessCapability{
				Protocol:  types.NetworkTCP,
				Direction: types.AccessIn,
				Ports: []types.PortRange{{
					Start: port,
					End:   port,
				}},
			})
		}
	}
	port, ok := mgrPortOf(listen)
	externalAddr, internalAddr := "", ""
	if ok {
		externalAddr = advertisedMgrAddr(viper.GetString("externalIP"), listen, port)
		internalAddr = advertisedMgrAddr(viper.GetString("internalIP"), listen, port)
	}
	reg := model.NodeRegistration{
		ID:         nodeName,
		Index:      nodeID,
		Type:       nodeType,
		Region:     viper.GetString("region"),
		ExternalIP: viper.GetString("externalIP"),
		InternalIP: viper.GetString("internalIP"),
		Inner: model.Inner{
			Scheme:       types.NetworkTCP,
			ExternalAddr: externalAddr,
			InternalAddr: internalAddr,
		},
		Service: services,
		Access:  access,
	}
	return reg, reg.Validate()
}

// advertisedMgrAddr 优先使用显式 IP；否则只在监听地址不是通配地址时复用监听地址。
func advertisedMgrAddr(ip, listen string, port uint16) string {
	if ip != "" {
		return net.JoinHostPort(ip, strconv.Itoa(int(port)))
	}
	host, _, err := net.SplitHostPort(listen)
	if err != nil || host == "" || host == "0.0.0.0" || host == "::" {
		return ""
	}
	return listen
}

// mgrPortOf 从 host:port 中提取端口，供注册信息复用。
func mgrPortOf(addr string) (uint16, bool) {
	_, raw, err := net.SplitHostPort(addr)
	if err != nil {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 || n > 65535 {
		return 0, false
	}
	return uint16(n), true
}
