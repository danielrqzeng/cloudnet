package mgr

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/danielrqzeng/cloudnet/internal/api"
)

type requestIDKey struct{}

type requestIDState struct {
	id string
}

// requestIDOf returns the request id echoed by the current API request. It is
// empty when readAPI has not handled the request.
func requestIDOf(r *http.Request) string {
	if state, ok := r.Context().Value(requestIDKey{}).(*requestIDState); ok {
		return state.id
	}
	return ""
}

// ensureRequestIDState returns the request with a mutable request-id holder in
// its context, creating the holder when it is not there yet.
func ensureRequestIDState(r *http.Request) (*http.Request, *requestIDState) {
	if state, ok := r.Context().Value(requestIDKey{}).(*requestIDState); ok {
		return r, state
	}
	state := &requestIDState{}
	return r.WithContext(context.WithValue(r.Context(), requestIDKey{}, state)), state
}

// maxRequestIDPeekBytes bounds how much of a request body is read when an
// early auth/origin/role rejection needs to echo the caller's request_id.
const maxRequestIDPeekBytes = 1 << 20

func requestIDFromBody(body []byte) string {
	var probe struct {
		RequestID string `json:"request_id"`
	}
	if json.NewDecoder(bytes.NewReader(body)).Decode(&probe) != nil {
		return ""
	}
	return strings.TrimSpace(probe.RequestID)
}

// carryRequestID recovers the caller's request_id from the envelope before a
// rejection that happens before readAPI (missing credentials, a cookie request
// from another origin, or an insufficient role). At most 1 MiB is read and the
// body is restored so the request bytes are not consumed by the peek.
func carryRequestID(r *http.Request) *http.Request {
	r, state := ensureRequestIDState(r)
	if state.id != "" || r.Body == nil {
		return r
	}
	orig := r.Body
	body, err := io.ReadAll(io.LimitReader(orig, maxRequestIDPeekBytes))
	r.Body = struct {
		io.Reader
		io.Closer
	}{io.MultiReader(bytes.NewReader(body), orig), orig}
	if err != nil {
		return r
	}
	if id := requestIDFromBody(body); id != "" {
		state.id = id
	}
	return r
}

// readAPI decodes a request envelope into dst. On failure it writes a complete
// error envelope (echoing request_id when the body provided one) and returns
// false. Destination validation failures are server errors, not client errors.
func (s *Server) readAPI(w http.ResponseWriter, r *http.Request, dst any) bool {
	return s.readAPIWithLimit(w, r, dst, 1<<20)
}

// readAPIWithLimit is readAPI with an explicit request body limit. Node routes
// that historically accepted larger payloads use their original limits instead
// of the 1 MiB default.
func (s *Server) readAPIWithLimit(w http.ResponseWriter, r *http.Request, dst any, limit int64) bool {
	rctx, state := ensureRequestIDState(r)
	*r = *rctx
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			s.apiError(w, r, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		s.apiError(w, r, http.StatusBadRequest, "invalid request body")
		return false
	}
	// Recover the caller's request_id before validation so every failure can
	// echo it. A body that is not valid JSON at all gets a generated id.
	if id := requestIDFromBody(body); id != "" {
		state.id = id
	}
	if _, err := api.DecodeRequest(body, dst); err != nil {
		if errors.Is(err, api.ErrInvalidDestination) {
			s.apiError(w, r, http.StatusInternalServerError, "invalid response destination")
			return false
		}
		s.apiError(w, r, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

// apiData writes a successful response envelope with HTTP 200 and code 0.
func (s *Server) apiData(w http.ResponseWriter, r *http.Request, data any) {
	raw, err := json.Marshal(data)
	if err != nil {
		s.apiError(w, r, http.StatusInternalServerError, "encode response: "+err.Error())
		return
	}
	if len(raw) == 0 || string(raw) == "null" {
		raw = json.RawMessage(`{}`)
	}
	s.writeEnvelope(w, r, http.StatusOK, api.Response{Code: 0, Msg: "", Data: raw})
}

// apiError writes a failure envelope. The envelope code equals the HTTP status
// and the data field is always the empty object.
func (s *Server) apiError(w http.ResponseWriter, r *http.Request, status int, msg string) {
	if status == 0 {
		status = http.StatusInternalServerError
	}
	if strings.TrimSpace(msg) == "" {
		msg = http.StatusText(status)
	}
	s.writeEnvelope(w, r, status, api.Response{Code: status, Msg: msg, Data: json.RawMessage(`{}`)})
}

func (s *Server) writeEnvelope(w http.ResponseWriter, r *http.Request, status int, resp api.Response) {
	if resp.RequestID == "" {
		resp.RequestID = requestIDOf(r)
	}
	if resp.RequestID == "" {
		resp.RequestID = api.NewRequestID()
	}
	if resp.Time == 0 {
		resp.Time = time.Now().UnixMilli()
	}
	if len(resp.Data) == 0 {
		resp.Data = json.RawMessage(`{}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(resp)
}

// textParam accepts a JSON string or a JSON scalar literal (number or bool)
// and exposes it as text. It lets API handlers accept form-derived values
// without rejecting a legitimate number.
type textParam string

func (t *textParam) UnmarshalJSON(b []byte) error {
	trimmed := strings.TrimSpace(string(b))
	if trimmed == "null" {
		*t = ""
		return nil
	}
	if strings.HasPrefix(trimmed, `"`) {
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*t = textParam(v)
		return nil
	}
	*t = textParam(trimmed)
	return nil
}
