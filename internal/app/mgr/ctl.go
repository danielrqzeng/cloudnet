package appmgr

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"

	"github.com/danielrqzeng/cloudnet/internal/api"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

// runCtl 调用 mgr 管理 API。全局参数（--mgr/--token）必须在子命令之前，
// 子命令自己的参数（--limit/--ttl/--out）放在子命令之后。
func runCtl(args []string) error {
	fs := flag.NewFlagSet(types.CommandCtl, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	mgrURL := fs.String("mgr", types.DefaultMgrURL, "mgr base URL")
	token := fs.String("token", "", "admin bearer token")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return nil
		}
		return err
	}
	rest := fs.Args()
	if len(rest) == 0 {
		return fmt.Errorf("ctl requires a subcommand")
	}

	// call 调用 mgr 用户 API：所有命令都 POST 一个 {request_id,time,data} 信封，
	// 成功时只把响应信封的 data 写到 out。
	call := func(path string, payload any, out io.Writer) error {
		if payload == nil {
			payload = map[string]any{}
		}
		body, err := api.EncodeRequest(payload)
		if err != nil {
			return err
		}
		req, err := http.NewRequest(http.MethodPost, *mgrURL+"/cloudnet/mgr/api/v1/"+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		if *token != "" {
			req.Header.Set("Authorization", "Bearer "+*token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return err
		}
		var data json.RawMessage
		decodeErr := api.DecodeResponse(raw, &data)
		if decodeErr != nil || resp.StatusCode != http.StatusOK {
			var apiErr *api.Error
			if errors.As(decodeErr, &apiErr) {
				return fmt.Errorf("%s: %s", resp.Status, apiErr.Msg)
			}
			if resp.StatusCode != http.StatusOK {
				if len(raw) > 4096 {
					raw = raw[:4096]
				}
				return fmt.Errorf("%s: %s", resp.Status, raw)
			}
			return decodeErr
		}
		_, err = out.Write(append(data, '\n'))
		return err
	}

	// 按子命令分发；每个分支只解析自己需要的参数。
	switch rest[0] {
	case types.CommandNodes:
		return call("nodes/list", nil, os.Stdout)
	case types.CommandTopology:
		return call("topology/get", nil, os.Stdout)
	case types.CommandSessions:
		sfs := flag.NewFlagSet(types.CommandSessions, flag.ContinueOnError)
		sfs.SetOutput(os.Stderr)
		limit := sfs.Int("limit", 20, "max session records")
		if err := sfs.Parse(rest[1:]); err != nil {
			return err
		}
		return call("sessions/list", map[string]int{"limit": *limit}, os.Stdout)
	case types.CommandConfig:
		if len(rest) < 2 {
			return fmt.Errorf("config requires: get KEY | set KEY VALUE")
		}
		switch rest[1] {
		case types.CommandGet:
			if len(rest) != 3 {
				return fmt.Errorf("config get requires exactly KEY")
			}
			return call("config/get", map[string]string{"key": rest[2]}, os.Stdout)
		case types.CommandSet:
			if len(rest) != 4 {
				return fmt.Errorf("config set requires KEY VALUE")
			}
			return call("config/set", map[string]string{"key": rest[2], "value": rest[3]}, os.Stdout)
		default:
			return fmt.Errorf("unknown config command %q", rest[1])
		}
	case types.CommandIssueToken:
		ifs := flag.NewFlagSet(types.CommandIssueToken, flag.ContinueOnError)
		ifs.SetOutput(os.Stderr)
		ttl := ifs.Int("ttl", 3600, "token TTL seconds")
		if err := ifs.Parse(rest[1:]); err != nil {
			return err
		}
		if ifs.NArg() != 1 {
			return fmt.Errorf("issue-token requires NODE_ID")
		}
		return call("join-tokens/create",
			map[string]any{
				"node_id":     ifs.Arg(0),
				"ttl_seconds": *ttl,
			}, os.Stdout)
	case types.CommandRevoke:
		if len(rest) != 2 {
			return fmt.Errorf("revoke requires SERIAL")
		}
		return call("certificates/revoke", map[string]string{"serial": rest[1]}, os.Stdout)
	case types.CommandCRL:
		cfs := flag.NewFlagSet(types.CommandCRL, flag.ContinueOnError)
		cfs.SetOutput(os.Stderr)
		out := cfs.String("out", "", "write CRL to this file")
		if err := cfs.Parse(rest[1:]); err != nil {
			return err
		}
		body, err := api.EncodeRequest(map[string]any{})
		if err != nil {
			return err
		}
		// CRL 是公开的节点 API，不携带 mgr 管理令牌。
		req, err := http.NewRequest(http.MethodPost, *mgrURL+"/cloudnet/node/api/v1/crl", bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return err
		}
		var data struct {
			CRLPEM string `json:"crl_pem"`
		}
		decodeErr := api.DecodeResponse(raw, &data)
		if decodeErr != nil || resp.StatusCode != http.StatusOK {
			var apiErr *api.Error
			if errors.As(decodeErr, &apiErr) {
				return fmt.Errorf("%s: %s", resp.Status, apiErr.Msg)
			}
			if resp.StatusCode != http.StatusOK {
				if len(raw) > 4096 {
					raw = raw[:4096]
				}
				return fmt.Errorf("%s: %s", resp.Status, raw)
			}
			return fmt.Errorf("crl response: %w", decodeErr)
		}
		if data.CRLPEM == "" {
			return fmt.Errorf("crl response is missing crl_pem")
		}
		if *out == "" {
			_, err = io.WriteString(os.Stdout, data.CRLPEM)
			return err
		}
		return os.WriteFile(*out, []byte(data.CRLPEM), 0o644)
	default:
		return fmt.Errorf("unknown ctl command %q", rest[0])
	}
}
