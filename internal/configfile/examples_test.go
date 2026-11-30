package configfile_test

import (
	"testing"

	appendpoint "github.com/danielrqzeng/cloudnet/internal/app/endpoint"
	appmgr "github.com/danielrqzeng/cloudnet/internal/app/mgr"
	appproxy "github.com/danielrqzeng/cloudnet/internal/app/proxy"
	"github.com/danielrqzeng/cloudnet/internal/configfile"
)

func TestExampleConfigsMatchFlags(t *testing.T) {
	checks := map[string]func() error{
		"../../configs/endpoint.yaml": func() error {
			return configfile.Apply(appendpoint.NewCommand(), "../../configs/endpoint.yaml")
		},
		"../../configs/proxy.yaml": func() error {
			return configfile.Apply(appproxy.NewCommand(), "../../configs/proxy.yaml")
		},
		"../../configs/mgr.yaml": func() error {
			return configfile.Apply(appmgr.NewCommand(), "../../configs/mgr.yaml")
		},
	}
	for path, apply := range checks {
		if err := apply(); err != nil {
			t.Fatalf("%s: %v", path, err)
		}
	}
}
