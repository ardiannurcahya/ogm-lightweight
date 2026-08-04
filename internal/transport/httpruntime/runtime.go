// Package httpruntime provides shared HTTP routing, limits, errors, logging,
// health, and readiness for all HTTP transports.
package httpruntime

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"runtime/debug"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

const (
	RequestIDHeader    = "X-Request-ID"
	maxPanicStackBytes = 64 << 10
)

type Options struct {
	MaxBodyBytes   int64
	RequestTimeout time.Duration
}

type Readiness interface {
	Ready(context.Context) error
}

type Runtime struct {
	options   Options
	readiness Readiness
	logger    *slog.Logger
	routes    []route
	draining  atomic.Bool
	id        func() string
}

type route struct {
	method    string
	path      string
	handler   http.Handler
	streaming bool
}

type routeState struct {
	pattern string
}

type contextKey int

const (
	requestIDKey contextKey = iota
	routeStateKey
)

func New(options Options, readiness Readiness, logger *slog.Logger) *Runtime {
	runtime := &Runtime{options: options, readiness: readiness, logger: logger, id: newRequestID}
	runtime.Handle(http.MethodGet, "/health", http.HandlerFunc(runtime.health))
	runtime.Handle(http.MethodGet, "/ready", http.HandlerFunc(runtime.ready))
	return runtime
}

// Handle registers an exact route before the server starts.
func (r *Runtime) Handle(method, path string, handler http.Handler) {
	r.routes = append(r.routes, route{method: method, path: path, handler: handler})
}

// HandleStreaming registers a route that can flush incremental responses. It
// still receives request IDs, limits, panic recovery, and access logging, but
// owns its session lifetime instead of using the per-request deadline.
func (r *Runtime) HandleStreaming(method, path string, handler http.Handler) {
	r.routes = append(r.routes, route{method: method, path: path, handler: handler, streaming: true})
}

func (r *Runtime) SetDraining() { r.draining.Store(true) }

func (r *Runtime) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	started := time.Now()
	requestID := r.id()
	state := &routeState{pattern: "unmatched"}
	streaming := r.isStreaming(request)
	ctx := request.Context()
	cancel := func() {}
	if !streaming {
		ctx, cancel = context.WithTimeout(ctx, r.options.RequestTimeout)
	} else {
		_ = http.NewResponseController(writer).SetWriteDeadline(time.Time{})
	}
	defer cancel()
	ctx = context.WithValue(ctx, requestIDKey, requestID)
	ctx = context.WithValue(ctx, routeStateKey, state)
	request = request.WithContext(ctx)
	request.Body = http.MaxBytesReader(writer, request.Body, r.options.MaxBodyBytes)

	writer.Header().Set(RequestIDHeader, requestID)
	response := newTrackedResponse(writer, ctx, requestID)
	var panicValue any
	var panicStack []byte
	func() {
		defer func() {
			panicValue = recover()
			if panicValue != nil {
				stack := debug.Stack()
				if len(stack) > maxPanicStackBytes {
					stack = stack[:maxPanicStackBytes]
				}
				panicStack = stack
			}
		}()
		r.dispatch(response, request, state)
	}()

	result := "success"
	if panicValue != nil {
		r.logger.Error("handler panic recovered",
			"request_id", requestID,
			"method", request.Method,
			"route", state.pattern,
			"panic", fmt.Sprintf("%v", panicValue),
			"stack", string(panicStack),
		)
		if !response.wroteHeader {
			response.reset(requestID)
			response.allowExpired = true
			writePublicError(response, requestID, http.StatusInternalServerError, string(domain.ErrorInternal), "internal server error")
			result = "internal"
		} else {
			// Headers and a partial body are already committed; a status change
			// is impossible. Re-raise so net/http closes the connection instead
			// of delivering a truncated 200 body.
			panic(panicValue)
		}
	} else if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		if !response.wroteHeader {
			response.reset(requestID)
			response.allowExpired = true
			writePublicError(response, requestID, http.StatusGatewayTimeout, "request_timeout", "request timed out")
		}
		result = "timeout"
	} else if response.transportErr != nil {
		result = "transport_error"
	} else if response.status >= http.StatusBadRequest {
		result = "error"
	}
	if !response.wroteHeader {
		response.Header().Set(RequestIDHeader, requestID)
	}

	r.logger.Info("http request",
		"request_id", requestID,
		"method", request.Method,
		"route", state.pattern,
		"status", response.status,
		"response_bytes", response.bytes,
		"duration_ms", time.Since(started).Milliseconds(),
		"result", result,
	)
}

func (r *Runtime) isStreaming(request *http.Request) bool {
	for _, route := range r.routes {
		if route.streaming && route.method == request.Method && route.path == request.URL.Path {
			return true
		}
	}
	return false
}

func (r *Runtime) dispatch(writer http.ResponseWriter, request *http.Request, state *routeState) {
	var allowedMethods []string
	for _, route := range r.routes {
		if route.path != request.URL.Path {
			continue
		}
		state.pattern = route.path
		if route.method == request.Method {
			route.handler.ServeHTTP(writer, request)
			return
		}
		allowedMethods = append(allowedMethods, route.method)
	}
	if len(allowedMethods) > 0 {
		sort.Strings(allowedMethods)
		writer.Header().Set("Allow", strings.Join(allowedMethods, ", "))
		writePublicError(writer, RequestID(request.Context()), http.StatusMethodNotAllowed, string(domain.ErrorInvalidArgument), "method not allowed")
		return
	}
	writePublicError(writer, RequestID(request.Context()), http.StatusNotFound, string(domain.ErrorNotFound), "resource not found")
}

func (r *Runtime) health(writer http.ResponseWriter, request *http.Request) {
	writeJSON(writer, http.StatusOK, map[string]string{"status": "ok"})
}

func (r *Runtime) ready(writer http.ResponseWriter, request *http.Request) {
	if r.draining.Load() || r.readiness == nil || r.readiness.Ready(request.Context()) != nil {
		writePublicError(writer, RequestID(request.Context()), http.StatusServiceUnavailable, "not_ready", "service is not ready")
		return
	}
	writeJSON(writer, http.StatusOK, map[string]string{"status": "ready"})
}

func RequestID(ctx context.Context) string {
	requestID, _ := ctx.Value(requestIDKey).(string)
	return requestID
}

func WriteDomainError(writer http.ResponseWriter, request *http.Request, err error) {
	var domainError *domain.Error
	if !errors.As(err, &domainError) {
		writePublicError(writer, RequestID(request.Context()), http.StatusInternalServerError, string(domain.ErrorInternal), "internal server error")
		return
	}
	status, code, message := domainErrorMapping(domainError.Code())
	writePublicError(writer, RequestID(request.Context()), status, code, message)
}

func DecodeJSON(writer http.ResponseWriter, request *http.Request, target any) bool {
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		writeDecodeError(writer, request, err)
		return false
	}
	var extra any
	err := decoder.Decode(&extra)
	if errors.Is(err, io.EOF) {
		return true
	}
	var maxBytesError *http.MaxBytesError
	if errors.As(err, &maxBytesError) {
		writeDecodeError(writer, request, err)
		return false
	}
	writePublicError(writer, RequestID(request.Context()), http.StatusBadRequest, string(domain.ErrorInvalidArgument), "request body must contain one JSON value")
	return false
}

func writeDecodeError(writer http.ResponseWriter, request *http.Request, err error) {
	var maxBytesError *http.MaxBytesError
	if errors.As(err, &maxBytesError) {
		writePublicError(writer, RequestID(request.Context()), http.StatusRequestEntityTooLarge, string(domain.ErrorResourceExhausted), "request body is too large")
		return
	}
	writePublicError(writer, RequestID(request.Context()), http.StatusBadRequest, string(domain.ErrorInvalidArgument), "request body must be valid JSON")
}

func domainErrorMapping(code domain.ErrorCode) (int, string, string) {
	switch code {
	case domain.ErrorInvalidArgument:
		return http.StatusBadRequest, string(code), "invalid argument"
	case domain.ErrorUnauthenticated:
		return http.StatusUnauthorized, string(code), "authentication is required"
	case domain.ErrorPermissionDenied:
		return http.StatusForbidden, string(code), "permission denied"
	case domain.ErrorNotFound:
		return http.StatusNotFound, string(code), "resource not found"
	case domain.ErrorConflict:
		return http.StatusConflict, string(code), "resource conflict"
	case domain.ErrorFailedPrecondition:
		return http.StatusPreconditionFailed, string(code), "precondition failed"
	case domain.ErrorRateLimited:
		return http.StatusTooManyRequests, string(code), "rate limit exceeded"
	case domain.ErrorResourceExhausted:
		return http.StatusRequestEntityTooLarge, string(code), "resource limit exceeded"
	case domain.ErrorProviderUnavailable:
		return http.StatusServiceUnavailable, string(code), "provider is unavailable"
	case domain.ErrorInternal:
		return http.StatusInternalServerError, string(code), "internal server error"
	default:
		return http.StatusInternalServerError, string(domain.ErrorInternal), "internal server error"
	}
}

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

func writePublicError(writer http.ResponseWriter, requestID string, status int, code, message string) {
	writeJSON(writer, status, errorEnvelope{Error: errorBody{Code: code, Message: message, RequestID: requestID}})
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	encoded, err := json.Marshal(value)
	if err != nil {
		// The value cannot be encoded: fail with a safe generic 500 before any
		// success header is committed instead of shipping a truncated 200 body.
		writePublicError(writer, writer.Header().Get(RequestIDHeader), http.StatusInternalServerError, string(domain.ErrorInternal), "internal server error")
		return
	}
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(status)
	if _, err := writer.Write(append(encoded, '\n')); err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		slog.Warn("write JSON response failed",
			"request_id", writer.Header().Get(RequestIDHeader),
			"status", status,
			"error", err,
		)
	}
}

type trackedResponse struct {
	writer       http.ResponseWriter
	ctx          context.Context
	status       int
	bytes        int
	wroteHeader  bool
	allowExpired bool
	requestID    string
	transportErr error
}

func newTrackedResponse(writer http.ResponseWriter, ctx context.Context, requestID string) *trackedResponse {
	return &trackedResponse{writer: writer, ctx: ctx, status: http.StatusOK, requestID: requestID}
}

func (w *trackedResponse) Header() http.Header { return w.writer.Header() }

func (w *trackedResponse) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	if w.ctx.Err() != nil && !w.allowExpired {
		return
	}
	if status < 100 || status > 999 {
		panic("invalid HTTP status code")
	}
	w.writer.Header().Set(RequestIDHeader, w.requestID)
	if status >= 100 && status < 200 && status != http.StatusSwitchingProtocols {
		w.writer.WriteHeader(status)
		return
	}
	w.status = status
	w.wroteHeader = true
	w.writer.WriteHeader(status)
}

func (w *trackedResponse) Write(content []byte) (int, error) {
	if err := w.ctx.Err(); err != nil && !w.allowExpired {
		return 0, err
	}
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
		if !w.wroteHeader {
			return 0, w.ctx.Err()
		}
	}
	written, err := w.writer.Write(content)
	w.bytes += written
	if err != nil {
		w.transportErr = err
	}
	return written, err
}

func (w *trackedResponse) Flush() {
	_ = w.FlushError()
}

func (w *trackedResponse) FlushError() error {
	if w.ctx.Err() != nil && !w.allowExpired {
		return w.ctx.Err()
	}
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
		if !w.wroteHeader {
			return w.ctx.Err()
		}
	}
	err := http.NewResponseController(w.writer).Flush()
	if err != nil {
		w.transportErr = err
	}
	return err
}

func (w *trackedResponse) SetReadDeadline(deadline time.Time) error {
	return http.NewResponseController(w.writer).SetReadDeadline(deadline)
}

func (w *trackedResponse) SetWriteDeadline(deadline time.Time) error {
	return http.NewResponseController(w.writer).SetWriteDeadline(deadline)
}

func (w *trackedResponse) EnableFullDuplex() error {
	return http.NewResponseController(w.writer).EnableFullDuplex()
}

func (w *trackedResponse) reset(requestID string) {
	for key := range w.writer.Header() {
		w.writer.Header().Del(key)
	}
	w.writer.Header().Set(RequestIDHeader, requestID)
}

func newRequestID() string {
	var value [16]byte
	if _, err := rand.Read(value[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(value[:])
}
