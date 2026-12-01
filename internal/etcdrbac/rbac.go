package etcdrbac

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	clientv3 "go.etcd.io/etcd/client/v3"
)

// Bootstrap creates the root user and enables etcd auth. It must be called
// while auth is still disabled.
func Bootstrap(ctx context.Context, cli *clientv3.Client, rootUser, rootPass string) error {
	if rootUser == "" || rootPass == "" {
		return fmt.Errorf("root user and password are required")
	}
	if _, err := cli.RoleAdd(ctx, "root"); err != nil && !already(err) {
		return err
	}
	if _, err := cli.UserAdd(ctx, rootUser, rootPass); err != nil && !already(err) {
		return err
	}
	if _, err := cli.UserGrantRole(ctx, rootUser, "root"); err != nil {
		return err
	}
	if _, err := cli.AuthEnable(ctx); err != nil && !already(err) {
		return err
	}
	return nil
}

func already(err error) bool {
	return strings.Contains(err.Error(), "already exists")
}

// Credentials are per-node etcd credentials.
type Credentials struct {
	// User is the etcd username.
	User string `json:"user"`
	// Password is the etcd password.
	Password string `json:"password"`
}

// Manager provisions etcd RBAC users and roles.
type Manager struct {
	cli    *clientv3.Client
	prefix string
}

// New creates an etcd RBAC manager.
func New(cli *clientv3.Client, prefix string) *Manager {
	return &Manager{cli: cli, prefix: prefix}
}

// ProvisionNode creates a role/user limited to this node's keys.
func (m *Manager) ProvisionNode(ctx context.Context, nodeID string, index uint32) (Credentials, error) {
	role := "node-" + sanitize(nodeID)
	pass, err := randomPassword()
	if err != nil {
		return Credentials{}, err
	}
	if _, err := m.cli.RoleAdd(ctx, role); err != nil && !already(err) {
		return Credentials{}, err
	}
	perms := []struct {
		key  string
		perm clientv3.PermissionType
	}{
		{fmt.Sprintf("%s/nodes/%s", m.prefix, nodeID), clientv3.PermissionType(clientv3.PermReadWrite)},
		{fmt.Sprintf("%s/stats/%d", m.prefix, index), clientv3.PermissionType(clientv3.PermReadWrite)},
		{m.prefix + "/nodes/", clientv3.PermissionType(clientv3.PermRead)},
		{m.prefix + "/topology/", clientv3.PermissionType(clientv3.PermRead)},
		{m.prefix + "/config/", clientv3.PermissionType(clientv3.PermRead)},
	}
	for _, p := range perms {
		if _, err := m.cli.RoleGrantPermission(ctx, role, p.key, clientv3.GetPrefixRangeEnd(p.key), p.perm); err != nil {
			return Credentials{}, err
		}
	}
	if _, err := m.cli.UserAdd(ctx, role, pass); err != nil {
		if !already(err) {
			return Credentials{}, err
		}
		if _, err := m.cli.UserChangePassword(ctx, role, pass); err != nil {
			return Credentials{}, err
		}
	}
	if _, err := m.cli.UserGrantRole(ctx, role, role); err != nil {
		return Credentials{}, err
	}
	return Credentials{User: role, Password: pass}, nil
}

func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, s)
}

func randomPassword() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
