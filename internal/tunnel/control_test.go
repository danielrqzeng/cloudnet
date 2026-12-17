package tunnel

import "testing"

func TestControlRoundTrip(t *testing.T) {
	in := ControlRequest{
		Version:      1,
		Op:           ControlConnect,
		RequestID:    "req-1",
		CapabilityID: "udp-egress",
		Protocol:     "udp",
		Target:       "203.0.113.10:40000",
	}
	b, err := EncodeControl(in)
	if err != nil {
		t.Fatal(err)
	}
	var out ControlRequest
	if err := DecodeControl(b, &out); err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("got %+v want %+v", out, in)
	}
}

func TestControlResponseRoundTrip(t *testing.T) {
	in := ControlResponse{
		Version:    1,
		RequestID:  "req-1",
		OK:         true,
		LeaseID:    "ls-1",
		Port:       445,
		BoundAddr:  "0.0.0.0:445",
		ExpiresIn:  60,
		RenewAfter: 20,
	}
	b, err := EncodeControl(in)
	if err != nil {
		t.Fatal(err)
	}
	var out ControlResponse
	if err := DecodeControl(b, &out); err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Fatalf("got %+v want %+v", out, in)
	}
}

func TestCreatedAtCompatibility(t *testing.T) {
	var old ControlRequest
	if err := DecodeControl([]byte(`{"v":1,"op":"connect","request_id":"r1"}`), &old); err != nil {
		t.Fatal(err)
	}
	if old.CreatedAt != 0 {
		t.Fatalf("old request CreatedAt = %d", old.CreatedAt)
	}
	newReq := ControlRequest{Version: 1, Op: ControlConnect, RequestID: "r2", CreatedAt: 300}
	b, err := EncodeControl(newReq)
	if err != nil {
		t.Fatal(err)
	}
	var decoded ControlRequest
	if err := DecodeControl(b, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.CreatedAt != 300 {
		t.Fatalf("CreatedAt = %d", decoded.CreatedAt)
	}
	var meta IngressMeta
	if err := DecodeControl([]byte(`{"lease_id":"l1","created_at":600}`), &meta); err != nil {
		t.Fatal(err)
	}
	if meta.CreatedAt != 600 {
		t.Fatalf("IngressMeta.CreatedAt = %d", meta.CreatedAt)
	}
}
