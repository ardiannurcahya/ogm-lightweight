package extraction

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/config"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

func TestOpenAICompatibleStructuredRequestAndResult(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer protected" {
			t.Error("missing authorization")
		}
		var request map[string]any
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatal(err)
		}
		format := request["response_format"].(map[string]any)
		if format["type"] != "json_schema" {
			t.Fatalf("response format = %#v", format)
		}
		content := `{"entities":[{"ref":"r","type":"repository","name":"OGM"}],"relations":[],"traits":[{"kind":"negative","statement":"Do not retry forever","warning":"Unbounded retries hang","penalty":0.8}]}`
		_ = json.NewEncoder(w).Encode(map[string]any{"choices": []any{map[string]any{"message": map[string]any{"content": content}}}})
	}))
	defer server.Close()
	provider := testProvider(server.URL, time.Second, 0, 1)
	result, err := provider.Extract(context.Background(), Request{Content: json.RawMessage(`{"summary":"safe"}`)})
	if err != nil || len(result.Entities) != 1 || len(result.Traits) != 1 {
		t.Fatalf("Extract() = %+v, %v", result, err)
	}
}

func TestOpenAICompatibleNormalizedFailures(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		code   domain.ErrorCode
	}{
		{"auth", http.StatusUnauthorized, `{}`, domain.ErrorUnauthenticated},
		{"rate", http.StatusTooManyRequests, `{}`, domain.ErrorRateLimited},
		{"malformed_envelope", http.StatusOK, `{`, domain.ErrorInvalidArgument},
		{"invalid_schema", http.StatusOK, `{"choices":[{"message":{"content":"{\"entities\":null,\"relations\":[],\"traits\":[]}"}}]}`, domain.ErrorInvalidArgument},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(test.status)
				_, _ = w.Write([]byte(test.body))
			}))
			defer server.Close()
			_, err := testProvider(server.URL, time.Second, 0, 1).Extract(context.Background(), Request{Content: json.RawMessage(`{}`)})
			var typed *domain.Error
			if !errors.As(err, &typed) || typed.Code() != test.code {
				t.Fatalf("error = %v, want %s", err, test.code)
			}
		})
	}
}

func TestOpenAICompatibleTimeoutRetryAndConcurrency(t *testing.T) {
	var calls atomic.Int32
	var active atomic.Int32
	var maximum atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		current := active.Add(1)
		defer active.Add(-1)
		for {
			old := maximum.Load()
			if current <= old || maximum.CompareAndSwap(old, current) {
				break
			}
		}
		time.Sleep(20 * time.Millisecond)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"entities\":[],\"relations\":[],\"traits\":[]}"}}]}`))
	}))
	defer server.Close()
	provider := testProvider(server.URL, time.Second, 1, 1)
	provider.sleep = func(context.Context, time.Duration) error { return nil }
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := provider.Extract(context.Background(), Request{Content: json.RawMessage(`{}`)})
			done <- err
		}()
	}
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if maximum.Load() != 1 {
		t.Fatalf("maximum concurrency = %d", maximum.Load())
	}

	timeoutServer := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { time.Sleep(50 * time.Millisecond) }))
	defer timeoutServer.Close()
	_, err := testProvider(timeoutServer.URL, 5*time.Millisecond, 1, 1).Extract(context.Background(), Request{Content: json.RawMessage(`{}`)})
	var typed *domain.Error
	if !errors.As(err, &typed) || typed.Code() != domain.ErrorProviderUnavailable {
		t.Fatalf("timeout error = %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

func TestOpenAICompatibleRetriesTransientFailure(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"entities\":[],\"relations\":[],\"traits\":[]}"}}]}`))
	}))
	defer server.Close()
	provider := testProvider(server.URL, time.Second, 1, 1)
	provider.sleep = func(context.Context, time.Duration) error { return nil }
	if _, err := provider.Extract(context.Background(), Request{Content: json.RawMessage(`{}`)}); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2", calls.Load())
	}
}

func TestSecureHTTPClientIgnoresEnvironmentProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	client := secureHTTPClient(config.ExtractionConfig{Timeout: time.Second})
	transport, ok := client.Transport.(*http.Transport)
	if !ok {
		t.Fatalf("transport type = %T", client.Transport)
	}
	if transport.Proxy != nil {
		t.Fatal("secure provider transport honors environment proxy")
	}
}

func testProvider(baseURL string, timeout time.Duration, retries, concurrency int) *OpenAICompatible {
	cfg := config.ExtractionConfig{BaseURL: baseURL, APIKey: "protected", Model: "fake", Timeout: timeout, Retries: retries, Concurrency: concurrency, AllowPrivateHTTP: true}
	return newOpenAICompatible(cfg, &http.Client{Timeout: timeout})
}
