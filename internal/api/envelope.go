// Package api defines the JSON request and response envelopes shared by the
// CloudNet manager and node HTTP APIs. It has no transport or business logic
// dependencies.
package api

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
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

// ErrInvalidDestination is wrapped by decode errors caused by a destination
// that is not a non-nil pointer. Callers can test for it with errors.Is.
var ErrInvalidDestination = errors.New("invalid destination")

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
// dst, which must be a non-nil pointer. On validation or decode errors the
// partially decoded Request is returned alongside the error so callers can
// echo its request_id. A data decode error leaves dst untouched.
func DecodeRequest(body []byte, dst any) (Request, error) {
	var req Request
	if err := json.Unmarshal(body, &req); err != nil {
		return req, fmt.Errorf("api: decode request: %w", err)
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

// DecodeResponse validates response metadata (request_id, time, and a JSON
// object data field) for both success and failure responses. A non-zero code
// then returns an *Error without inspecting dst, which may be nil. A zero code
// decodes data into dst, which must be a non-nil pointer; a data decode error
// leaves dst untouched. Callers remain responsible for comparing the HTTP
// status with the envelope code.
func DecodeResponse(body []byte, dst any) error {
	var resp Response
	if err := json.Unmarshal(body, &resp); err != nil {
		return fmt.Errorf("api: decode response: %w", err)
	}
	if strings.TrimSpace(resp.RequestID) == "" {
		return fmt.Errorf("api: decode response: request_id is required")
	}
	if resp.Time <= 0 {
		return fmt.Errorf("api: decode response: time must be positive")
	}
	if err := validateDataObject(resp.Data); err != nil {
		return fmt.Errorf("api: decode response: %w", err)
	}
	if resp.Code != 0 {
		return &Error{Code: resp.Code, Msg: resp.Msg}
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
	target := reflect.ValueOf(dst)
	tmp := reflect.New(target.Elem().Type())
	if err := json.Unmarshal(raw, tmp.Interface()); err != nil {
		return err
	}
	target.Elem().Set(tmp.Elem())
	return nil
}

func validateDestination(dst any) error {
	v := reflect.ValueOf(dst)
	if !v.IsValid() {
		return fmt.Errorf("%w: must be a non-nil pointer, got nil", ErrInvalidDestination)
	}
	if v.Kind() != reflect.Pointer {
		return fmt.Errorf("%w: must be a pointer, got %s", ErrInvalidDestination, v.Type())
	}
	if v.IsNil() {
		return fmt.Errorf("%w: must be a non-nil pointer, got nil %s", ErrInvalidDestination, v.Type())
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
