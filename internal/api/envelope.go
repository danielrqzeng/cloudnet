// Package api defines the JSON request and response envelopes shared by the
// CloudNet manager and node HTTP APIs. It has no transport or business logic
// dependencies.
package api

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"
)

// Request is the JSON envelope accepted by every CloudNet API endpoint.
type Request struct {
	RequestID string          `json:"request_id"`
	Time      int64           `json:"time"`
	Data      json.RawMessage `json:"data"`
}

// Response is the JSON envelope returned by every CloudNet API endpoint.
type Response struct {
	Code      int             `json:"code"`
	Msg       string          `json:"msg"`
	RequestID string          `json:"request_id"`
	Time      int64           `json:"time"`
	Data      json.RawMessage `json:"data"`
}

// Error is returned by DecodeResponse when the response envelope carries a
// non-zero code. The code equals the HTTP status of the failed request.
type Error struct {
	Code int
	Msg  string
}

// Error implements error.
func (e *Error) Error() string {
	if e == nil {
		return "api: <nil>"
	}
	if e.Msg == "" {
		return fmt.Sprintf("api: code %d", e.Code)
	}
	return fmt.Sprintf("api: code %d: %s", e.Code, e.Msg)
}

// NewRequestID returns a random 16-byte request ID encoded as 32 lowercase
// hexadecimal characters. It panics if the system random source fails.
func NewRequestID() string {
	id, err := newRequestID()
	if err != nil {
		panic(fmt.Sprintf("api: generate request ID: %v", err))
	}
	return id
}

func newRequestID() (string, error) {
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf[:]), nil
}

// EncodeRequest builds a request envelope for data with a fresh request_id and
// the current Unix millisecond timestamp. Data must marshal to a JSON object.
func EncodeRequest(data any) ([]byte, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return nil, fmt.Errorf("api: encode request data: %w", err)
	}
	if err := validateDataObject(raw); err != nil {
		return nil, fmt.Errorf("api: encode request: %w", err)
	}
	id, err := newRequestID()
	if err != nil {
		return nil, fmt.Errorf("api: generate request ID: %w", err)
	}
	body, err := json.Marshal(Request{
		RequestID: id,
		Time:      time.Now().UnixMilli(),
		Data:      raw,
	})
	if err != nil {
		return nil, fmt.Errorf("api: encode request: %w", err)
	}
	return body, nil
}

// DecodeRequest validates a request envelope and decodes its data object into
// dst, which must be a non-nil pointer. On validation errors the partially
// decoded Request is returned alongside the error so callers can echo its
// request_id.
func DecodeRequest(body []byte, dst any) (Request, error) {
	var req Request
	if err := json.Unmarshal(body, &req); err != nil {
		return Request{}, fmt.Errorf("api: decode request: %w", err)
	}
	if strings.TrimSpace(req.RequestID) == "" {
		return req, fmt.Errorf("api: decode request: request_id is required")
	}
	if req.Time <= 0 {
		return req, fmt.Errorf("api: decode request: time must be positive")
	}
	if err := validateDataObject(req.Data); err != nil {
		return req, fmt.Errorf("api: decode request: %w", err)
	}
	if err := decodeData(req.Data, dst); err != nil {
		return req, fmt.Errorf("api: decode request data: %w", err)
	}
	return req, nil
}

// DecodeResponse validates a response envelope and decodes its data object into
// dst, which must be a non-nil pointer. A non-zero code returns an *Error and
// leaves dst untouched; callers remain responsible for comparing the HTTP
// status with the envelope code.
func DecodeResponse(body []byte, dst any) error {
	var resp Response
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("api: decode response: %w", err)
	}
	if resp.Code != 0 {
		return &Error{Code: resp.Code, Msg: resp.Msg}
	}
	if err := validateDataObject(resp.Data); err != nil {
		return fmt.Errorf("api: decode response: %w", err)
	}
	if err := decodeData(resp.Data, dst); err != nil {
		return fmt.Errorf("api: decode response data: %w", err)
	}
	return nil
}

func decodeData(raw json.RawMessage, dst any) error {
	if err := validateDestination(dst); err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

func validateDestination(dst any) error {
	v := reflect.ValueOf(dst)
	if !v.IsValid() {
		return fmt.Errorf("destination must be a non-nil pointer, got nil")
	}
	if v.Kind() != reflect.Pointer {
		return fmt.Errorf("destination must be a pointer, got %s", v.Type())
	}
	if v.IsNil() {
		return fmt.Errorf("destination must be a non-nil pointer, got nil %s", v.Type())
	}
	return nil
}

func validateDataObject(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return fmt.Errorf("data is required")
	}
	if trimmed[0] != '{' || !json.Valid(trimmed) {
		return fmt.Errorf("data must be a JSON object")
	}
	return nil
}
