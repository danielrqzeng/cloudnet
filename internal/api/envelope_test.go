package api

import (
	"encoding/json"
	"errors"
	"regexp"
	"testing"
	"time"
)

const validRequestBody = `{"request_id":"req-1","time":1766500000000,"data":{"name":"alpha","count":2}}`

type testPayload struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

var requestIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func TestNewRequestID(t *testing.T) {
	seen := make(map[string]struct{})
	for i := 0; i < 128; i++ {
		id := NewRequestID()
		if !requestIDPattern.MatchString(id) {
			t.Fatalf("NewRequestID() = %q, want 32 lowercase hex characters", id)
		}
		if _, ok := seen[id]; ok {
			t.Fatalf("NewRequestID() returned duplicate %q", id)
		}
		seen[id] = struct{}{}
	}
}

func TestEncodeRequestRoundTrip(t *testing.T) {
	before := time.Now().UnixMilli()
	body, err := EncodeRequest(testPayload{Name: "alpha", Count: 2})
	if err != nil {
		t.Fatalf("EncodeRequest() error = %v", err)
	}
	after := time.Now().UnixMilli()

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatalf("EncodeRequest() returned invalid JSON: %v", err)
	}
	for _, key := range []string{"request_id", "time", "data"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("EncodeRequest() missing %q: %s", key, body)
		}
	}
	if len(fields) != 3 {
		t.Fatalf("EncodeRequest() produced %d fields, want 3: %s", len(fields), body)
	}

	var gotID string
	if err := json.Unmarshal(fields["request_id"], &gotID); err != nil {
		t.Fatalf("request_id is not a string: %v", err)
	}
	if !requestIDPattern.MatchString(gotID) {
		t.Fatalf("request_id = %q, want 32 lowercase hex characters", gotID)
	}
	var gotTime int64
	if err := json.Unmarshal(fields["time"], &gotTime); err != nil {
		t.Fatalf("time is not an integer: %v", err)
	}
	if gotTime < before || gotTime > after {
		t.Fatalf("time = %d, want within [%d, %d]", gotTime, before, after)
	}

	var decoded testPayload
	req, err := DecodeRequest(body, &decoded)
	if err != nil {
		t.Fatalf("DecodeRequest(EncodeRequest(...)) error = %v", err)
	}
	if req.RequestID != gotID || req.Time != gotTime {
		t.Fatalf("DecodeRequest() = %+v, want request_id %q and time %d", req, gotID, gotTime)
	}
	if decoded != (testPayload{Name: "alpha", Count: 2}) {
		t.Fatalf("DecodeRequest() data = %+v, want {alpha 2}", decoded)
	}

	var rawData map[string]any
	if err := json.Unmarshal(req.Data, &rawData); err != nil {
		t.Fatalf("request data is not an object: %v", err)
	}
}

func TestEncodeRequestRejectsNonObjectData(t *testing.T) {
	tests := []struct {
		name string
		data any
	}{
		{name: "nil", data: nil},
		{name: "array", data: []string{"alpha"}},
		{name: "string", data: "alpha"},
		{name: "number", data: 7},
		{name: "boolean", data: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := EncodeRequest(tt.data); err == nil {
				t.Fatalf("EncodeRequest(%#v) = nil error, want error", tt.data)
			}
		})
	}
}

func TestEncodeRequestRejectsUnmarshalableData(t *testing.T) {
	if _, err := EncodeRequest(map[string]any{"bad": make(chan int)}); err == nil {
		t.Fatal("EncodeRequest() = nil error, want marshal error")
	}
}

func TestErrorFormatting(t *testing.T) {
	if got, want := (&Error{Code: 400, Msg: "bad request"}).Error(), "api: code 400: bad request"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	if got, want := (&Error{Code: 500}).Error(), "api: code 500"; got != want {
		t.Fatalf("Error() = %q, want %q", got, want)
	}
	var nilErr *Error
	if got, want := nilErr.Error(), "api: <nil>"; got != want {
		t.Fatalf("(*Error)(nil).Error() = %q, want %q", got, want)
	}
}

func TestDecodeRequestSuccess(t *testing.T) {
	var dst testPayload
	req, err := DecodeRequest([]byte(validRequestBody), &dst)
	if err != nil {
		t.Fatalf("DecodeRequest() error = %v", err)
	}
	if req.RequestID != "req-1" {
		t.Fatalf("RequestID = %q, want %q", req.RequestID, "req-1")
	}
	if req.Time != 1766500000000 {
		t.Fatalf("Time = %d, want 1766500000000", req.Time)
	}
	if dst != (testPayload{Name: "alpha", Count: 2}) {
		t.Fatalf("data = %+v, want {alpha 2}", dst)
	}
}

func TestDecodeRequestAllowsEmptyObjectData(t *testing.T) {
	var dst testPayload
	req, err := DecodeRequest([]byte(`{"request_id":"req-empty","time":1,"data":{}}`), &dst)
	if err != nil {
		t.Fatalf("DecodeRequest() error = %v", err)
	}
	if req.RequestID != "req-empty" {
		t.Fatalf("RequestID = %q, want %q", req.RequestID, "req-empty")
	}
	if dst != (testPayload{}) {
		t.Fatalf("data = %+v, want zero payload", dst)
	}
}

func TestDecodeRequestRejectsInvalidDestination(t *testing.T) {
	var nilPointer *testPayload
	tests := []struct {
		name string
		dst  any
	}{
		{name: "nil destination", dst: nil},
		{name: "non-pointer destination", dst: testPayload{}},
		{name: "typed nil pointer destination", dst: nilPointer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := DecodeRequest([]byte(validRequestBody), tt.dst)
			if !errors.Is(err, ErrInvalidDestination) {
				t.Fatalf("DecodeRequest() error = %v, want ErrInvalidDestination", err)
			}
		})
	}
}

func TestDecodeRequestKeepsRequestIDAfterUnmarshalError(t *testing.T) {
	body := []byte(`{"request_id":"req-partial","time":"not-a-number","data":{}}`)
	var dst testPayload
	req, err := DecodeRequest(body, &dst)
	if err == nil {
		t.Fatal("DecodeRequest() = nil error, want unmarshal error")
	}
	if req.RequestID != "req-partial" {
		t.Fatalf("RequestID = %q, want %q after unmarshal error", req.RequestID, "req-partial")
	}
}

func TestDecodeRequestDataErrorLeavesDestinationUnchanged(t *testing.T) {
	original := testPayload{Name: "original", Count: 1}
	dst := original
	_, err := DecodeRequest([]byte(`{"request_id":"req-1","time":1,"data":{"name":"changed","count":"bad"}}`), &dst)
	if err == nil {
		t.Fatal("DecodeRequest() = nil error, want data decode error")
	}
	if dst != original {
		t.Fatalf("destination after failed decode = %+v, want unchanged %+v", dst, original)
	}
}

func TestDecodeRequestRejectsInvalidEnvelopes(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "missing request_id", body: `{"time":1,"data":{}}`},
		{name: "empty request_id", body: `{"request_id":"","time":1,"data":{}}`},
		{name: "blank request_id", body: `{"request_id":"  ","time":1,"data":{}}`},
		{name: "non-string request_id", body: `{"request_id":7,"time":1,"data":{}}`},
		{name: "missing time", body: `{"request_id":"req-1","data":{}}`},
		{name: "zero time", body: `{"request_id":"req-1","time":0,"data":{}}`},
		{name: "negative time", body: `{"request_id":"req-1","time":-1,"data":{}}`},
		{name: "non-integer time", body: `{"request_id":"req-1","time":1.5,"data":{}}`},
		{name: "string time", body: `{"request_id":"req-1","time":"1","data":{}}`},
		{name: "missing data", body: `{"request_id":"req-1","time":1}`},
		{name: "null data", body: `{"request_id":"req-1","time":1,"data":null}`},
		{name: "array data", body: `{"request_id":"req-1","time":1,"data":[]}`},
		{name: "string data", body: `{"request_id":"req-1","time":1,"data":"x"}`},
		{name: "number data", body: `{"request_id":"req-1","time":1,"data":7}`},
		{name: "boolean data", body: `{"request_id":"req-1","time":1,"data":true}`},
		{name: "trailing JSON", body: validRequestBody + `{}`},
		{name: "trailing garbage", body: validRequestBody + `garbage`},
		{name: "invalid JSON", body: `{"request_id":`},
		{name: "empty body", body: ``},
		{name: "data does not match destination", body: `{"request_id":"req-1","time":1,"data":{"name":42}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var dst testPayload
			if _, err := DecodeRequest([]byte(tt.body), &dst); err == nil {
				t.Fatalf("DecodeRequest(%s) = nil error, want error", tt.body)
			}
		})
	}
}

func TestDecodeResponseSuccess(t *testing.T) {
	body := `{"code":0,"msg":"","request_id":"req-2","time":1766500000123,"data":{"name":"alpha","count":2}}`
	var dst testPayload
	if err := DecodeResponse([]byte(body), &dst); err != nil {
		t.Fatalf("DecodeResponse() error = %v", err)
	}
	if dst != (testPayload{Name: "alpha", Count: 2}) {
		t.Fatalf("data = %+v, want {alpha 2}", dst)
	}
}

func TestDecodeResponseSuccessEmptyObjectData(t *testing.T) {
	body := `{"code":0,"msg":"","request_id":"req-3","time":1766500000123,"data":{}}`

	var dst testPayload
	if err := DecodeResponse([]byte(body), &dst); err != nil {
		t.Fatalf("DecodeResponse() error = %v", err)
	}
	if dst != (testPayload{}) {
		t.Fatalf("data = %+v, want zero payload", dst)
	}

	var raw map[string]any
	if err := DecodeResponse([]byte(body), &raw); err != nil {
		t.Fatalf("DecodeResponse() into map error = %v", err)
	}
	if raw == nil || len(raw) != 0 {
		t.Fatalf("data = %#v, want empty object", raw)
	}
}

func TestDecodeResponseFailure(t *testing.T) {
	body := `{"code":409,"msg":"node is busy","request_id":"req-4","time":1766500000456,"data":{}}`
	original := testPayload{Name: "unchanged", Count: 7}
	dst := original
	err := DecodeResponse([]byte(body), &dst)
	if err == nil {
		t.Fatal("DecodeResponse() error = nil, want *Error")
	}
	var apiErr *Error
	if !errors.As(err, &apiErr) {
		t.Fatalf("DecodeResponse() error = %T, want *Error", err)
	}
	if apiErr.Code != 409 || apiErr.Msg != "node is busy" {
		t.Fatalf("Error = %+v, want {Code:409 Msg:\"node is busy\"}", apiErr)
	}
	if dst != original {
		t.Fatalf("destination changed on error: %+v, want %+v", dst, original)
	}
	if apiErr.Error() == "" {
		t.Fatal("Error() = empty string")
	}
}

func TestDecodeResponseFailureIgnoresDestination(t *testing.T) {
	body := []byte(`{"code":401,"msg":"unauthorized","request_id":"req-5","time":1766500000999,"data":{}}`)
	tests := []struct {
		name string
		dst  any
	}{
		{name: "nil destination", dst: nil},
		{name: "non-pointer destination", dst: testPayload{}},
		{name: "typed nil pointer destination", dst: (*testPayload)(nil)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := DecodeResponse(body, tt.dst)
			var apiErr *Error
			if !errors.As(err, &apiErr) {
				t.Fatalf("DecodeResponse() error = %v, want *Error", err)
			}
			if apiErr.Code != 401 || apiErr.Msg != "unauthorized" {
				t.Fatalf("Error = %+v, want {Code:401 Msg:\"unauthorized\"}", apiErr)
			}
			if errors.Is(err, ErrInvalidDestination) {
				t.Fatalf("DecodeResponse() error = %v, want destination ignored for failure envelope", err)
			}
		})
	}
}

func TestDecodeResponseRejectsInvalidDestination(t *testing.T) {
	body := []byte(`{"code":0,"msg":"","request_id":"req-2","time":1766500000123,"data":{"name":"alpha","count":2}}`)
	var nilPointer *testPayload
	tests := []struct {
		name string
		dst  any
	}{
		{name: "nil destination", dst: nil},
		{name: "non-pointer destination", dst: testPayload{}},
		{name: "typed nil pointer destination", dst: nilPointer},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := DecodeResponse(body, tt.dst)
			if !errors.Is(err, ErrInvalidDestination) {
				t.Fatalf("DecodeResponse() error = %v, want ErrInvalidDestination", err)
			}
		})
	}
}

func TestDecodeResponseDataErrorLeavesDestinationUnchanged(t *testing.T) {
	body := []byte(`{"code":0,"msg":"","request_id":"req-2","time":1766500000123,"data":{"name":"changed","count":"bad"}}`)
	original := testPayload{Name: "original", Count: 1}
	dst := original
	if err := DecodeResponse(body, &dst); err == nil {
		t.Fatal("DecodeResponse() = nil error, want data decode error")
	}
	if dst != original {
		t.Fatalf("destination after failed decode = %+v, want unchanged %+v", dst, original)
	}
}

func TestDecodeResponseRejectsInvalidMetadata(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "success missing request_id", body: `{"code":0,"msg":"","time":1766500000123,"data":{}}`},
		{name: "success blank request_id", body: `{"code":0,"msg":"","request_id":"  ","time":1766500000123,"data":{}}`},
		{name: "success missing time", body: `{"code":0,"msg":"","request_id":"req-1","data":{}}`},
		{name: "success zero time", body: `{"code":0,"msg":"","request_id":"req-1","time":0,"data":{}}`},
		{name: "success negative time", body: `{"code":0,"msg":"","request_id":"req-1","time":-1,"data":{}}`},
		{name: "success missing data", body: `{"code":0,"msg":"","request_id":"req-1","time":1}`},
		{name: "success null data", body: `{"code":0,"msg":"","request_id":"req-1","time":1,"data":null}`},
		{name: "success array data", body: `{"code":0,"msg":"","request_id":"req-1","time":1,"data":[]}`},
		{name: "failure missing request_id", body: `{"code":409,"msg":"conflict","time":1766500000456,"data":{}}`},
		{name: "failure blank request_id", body: `{"code":409,"msg":"conflict","request_id":"","time":1766500000456,"data":{}}`},
		{name: "failure missing time", body: `{"code":409,"msg":"conflict","request_id":"req-4","data":{}}`},
		{name: "failure zero time", body: `{"code":409,"msg":"conflict","request_id":"req-4","time":0,"data":{}}`},
		{name: "failure negative time", body: `{"code":409,"msg":"conflict","request_id":"req-4","time":-1,"data":{}}`},
		{name: "failure missing data", body: `{"code":409,"msg":"conflict","request_id":"req-4","time":1766500000456}`},
		{name: "failure null data", body: `{"code":409,"msg":"conflict","request_id":"req-4","time":1766500000456,"data":null}`},
		{name: "failure array data", body: `{"code":409,"msg":"conflict","request_id":"req-4","time":1766500000456,"data":[]}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var dst testPayload
			err := DecodeResponse([]byte(tt.body), &dst)
			if err == nil {
				t.Fatal("DecodeResponse() = nil error, want metadata validation error")
			}
			var apiErr *Error
			if errors.As(err, &apiErr) {
				t.Fatalf("DecodeResponse() error = %v, want metadata validation error, not *Error", err)
			}
		})
	}
}

func TestDecodeResponseRejectsInvalidEnvelopes(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{name: "invalid JSON", body: `{"code":0`},
		{name: "empty body", body: ``},
		{name: "trailing JSON", body: `{"code":0,"msg":"","request_id":"req-1","time":1,"data":{}}{}`},
		{name: "trailing garbage", body: `{"code":0,"msg":"","request_id":"req-1","time":1,"data":{}} garbage`},
		{name: "missing data", body: `{"code":0,"msg":"","request_id":"req-1","time":1}`},
		{name: "null data", body: `{"code":0,"msg":"","request_id":"req-1","time":1,"data":null}`},
		{name: "array data", body: `{"code":0,"msg":"","request_id":"req-1","time":1,"data":[]}`},
		{name: "non-string data", body: `{"code":0,"msg":"","request_id":"req-1","time":1,"data":"x"}`},
		{name: "data does not match destination", body: `{"code":0,"msg":"","request_id":"req-1","time":1,"data":{"name":42}}`},
		{name: "non-integer code", body: `{"code":"0","msg":"","request_id":"req-1","time":1,"data":{}}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var dst testPayload
			err := DecodeResponse([]byte(tt.body), &dst)
			if err == nil {
				t.Fatalf("DecodeResponse(%s) = nil error, want error", tt.body)
			}
			var apiErr *Error
			if errors.As(err, &apiErr) {
				t.Fatalf("DecodeResponse(%s) error = %v, want non-API error", tt.body, err)
			}
		})
	}
}
