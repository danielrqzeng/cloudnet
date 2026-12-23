package types

import (
	"net"
	"testing"
)

func TestEgressPolicy(t *testing.T) {
	policy := EgressPolicy{
		Allow: []string{"10.0.0.0/8:443", "192.0.2.10", "2001:db8::/32:53"},
		Deny:  []string{"10.1.2.3"},
	}
	if err := policy.Validate(); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		ip   string
		port int
		want bool
	}{
		{"10.2.3.4", 443, true},
		{"10.2.3.4", 80, false},
		{"10.1.2.3", 443, false},
		{"192.0.2.10", 1, true},
		{"192.0.2.11", 1, false},
		{"2001:db8::1", 53, true},
		{"2001:db8::1", 54, false},
	}
	for _, c := range cases {
		if got := policy.Allows(net.ParseIP(c.ip), c.port); got != c.want {
			t.Errorf("%s:%d = %v, want %v", c.ip, c.port, got, c.want)
		}
	}
}

func TestEgressPolicyEmptyAllowsAll(t *testing.T) {
	var policy EgressPolicy
	if !policy.Allows(net.ParseIP("203.0.113.9"), 1234) {
		t.Fatal("empty policy should allow")
	}
}

func TestEgressPolicyRejectsInvalidRule(t *testing.T) {
	if err := (EgressPolicy{Allow: []string{"not-an-ip"}}).Validate(); err == nil {
		t.Fatal("expected error")
	}
}

func TestNodeIDRanges(t *testing.T) {
	cases := []struct {
		typ string
		min uint32
		max uint32
	}{
		{NodeTypeEmbed, 1, 299},
		{NodeTypeProxy, 300, 399},
		{NodeTypeMgr, 400, 499},
	}
	for _, tc := range cases {
		if err := ValidateNodeID(tc.typ, tc.min); err != nil {
			t.Fatalf("%s min: %v", tc.typ, err)
		}
		if err := ValidateNodeID(tc.typ, tc.max); err != nil {
			t.Fatalf("%s max: %v", tc.typ, err)
		}
		if err := ValidateNodeID(tc.typ, tc.min-1); err == nil {
			t.Fatalf("%s accepted %d", tc.typ, tc.min-1)
		}
		if err := ValidateNodeID(tc.typ, tc.max+1); err == nil {
			t.Fatalf("%s accepted %d", tc.typ, tc.max+1)
		}
	}
	if err := ValidateNodeID("unknown", 1); err == nil {
		t.Fatal("unknown type accepted")
	}
}
