package appmgr

import (
	"flag"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/pki"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// stringList 是可重复 flag 的字符串收集器，例如 --san a --san b。
type stringList []string

// String 返回逗号拼接的当前值，满足 flag.Value。
func (s *stringList) String() string { return strings.Join(*s, ",") }

// Set 追加一个 flag 值，满足 flag.Value。
func (s *stringList) Set(v string) error {
	*s = append(*s, v)
	return nil
}

// runPKI 生成一个临时 CA，并为 --nodes 中的每个节点签发证书和私钥。
func runPKI(args []string) error {
	fs := flag.NewFlagSet(types.CommandPKI, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	dir := fs.String("dir", "./deploy/demo/certs", "output directory")
	nodes := fs.String("nodes", "proxy-1,proxy-2", "comma-separated node ids")
	var sans, ips stringList
	fs.Var(&sans, "san", "DNS SAN for the issued certificates (repeatable)")
	fs.Var(&ips, "ip", "IP SAN for the issued certificates (repeatable)")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	// 1. 准备输出目录和 CA。
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return err
	}
	ca, err := pki.NewCA(types.DefaultDemoCAName)
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(*dir, "ca.pem"), ca.CertPEM, 0o644); err != nil {
		return err
	}
	// 2. 解析 SAN，再逐个节点生成 CSR、签发证书并落盘。
	var parsedIPs []net.IP
	for _, raw := range ips {
		ip := net.ParseIP(strings.TrimSpace(raw))
		if ip == nil {
			return fmt.Errorf("invalid IP %q", raw)
		}
		parsedIPs = append(parsedIPs, ip)
	}
	for _, id := range strings.Split(*nodes, ",") {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		key, csr, err := pki.NewCSR(id)
		if err != nil {
			return err
		}
		certPEM, err := ca.IssueWithSANs(csr, id, 30*24*time.Hour, sans, parsedIPs)
		if err != nil {
			return err
		}
		keyDER, err := marshalKey(key)
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(*dir, id+".pem"), certPEM, 0o644); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(*dir, id+"-key.pem"), keyDER, 0o600); err != nil {
			return err
		}
	}
	return nil
}
