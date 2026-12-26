package appmgr

import (
	"testing"

	"github.com/spf13/viper"

	"github.com/danielrqzeng/cloudnet/internal/configfile"
	"github.com/danielrqzeng/cloudnet/internal/mgr"
	"github.com/danielrqzeng/cloudnet/internal/types"
)

func setExampleNodeEnv(t *testing.T) {
	t.Helper()
	t.Setenv("CLOUDNET_NODE_ID", "100")
	t.Setenv("CLOUDNET_NODE_NAME", "mgr-hkg-1")
	t.Setenv("CLOUDNET_NODE_TYPE", "mgr")
	t.Setenv("CLOUDNET_REGION", "hkg")
	t.Setenv("CLOUDNET_EXTERNAL_IP", "203.0.113.100")
	t.Setenv("CLOUDNET_INTERNAL_IP", "10.0.0.100")
}

func loadMgrConfig(t *testing.T, path string) {
	t.Helper()
	if err := configfile.Load(path); err != nil {
		t.Fatal(err)
	}
}

func TestExampleConfigParses(t *testing.T) {
	setExampleNodeEnv(t)
	loadMgrConfig(t, "../../../configs/mgr.yaml")
	access, err := accessCapabilities()
	if err != nil {
		t.Fatal(err)
	}
	services, err := serviceCapabilities()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgrRegistration("0.0.0.0:8443", access, services); err != nil {
		t.Fatal(err)
	}
}

func TestExampleConfigAccounts(t *testing.T) {
	setExampleNodeEnv(t)
	loadMgrConfig(t, "../../../configs/mgr.yaml")
	var accounts []mgr.MgrAccountConfig
	if err := viper.UnmarshalKey("mgrAccounts", &accounts); err != nil {
		t.Fatal(err)
	}
	if len(accounts) == 0 {
		t.Fatal("example config must define mgrAccounts explicitly")
	}
	if _, err := mgr.LoadAccounts(accounts); err != nil {
		t.Fatalf("example mgrAccounts invalid: %v", err)
	}
}

func TestMgmtListenAddrRejectsNonTCP(t *testing.T) {
	if _, err := mgmtListenAddr([]types.AccessCapability{
		{
			Protocol:  types.NetworkTCP,
			Direction: types.AccessIn,
			BindIP:    "127.0.0.1",
			Ports: []types.PortRange{{
				Start: 8443,
				End:   8443,
			}},
		},
		{
			Protocol:  types.TransportQUIC,
			Direction: types.AccessIn,
			Ports: []types.PortRange{{
				Start: 8444,
				End:   8444,
			}},
		},
	}); err == nil {
		t.Fatal("expected non-tcp listener error")
	}
	addr, err := mgmtListenAddr([]types.AccessCapability{
		{
			Protocol:  types.NetworkTCP,
			Direction: types.AccessIn,
			BindIP:    "127.0.0.1",
			Ports: []types.PortRange{{
				Start: 8443,
				End:   8443,
			}},
		},
	})
	if err != nil || addr != "127.0.0.1:8443" {
		t.Fatalf("unexpected addr %q err %v", addr, err)
	}
}
