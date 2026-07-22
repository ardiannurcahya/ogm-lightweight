package extraction

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"math/rand"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ardiannurcahya/ogm-lightweight/internal/config"
	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

const maxProviderResponse = 1 << 20

type OpenAICompatible struct {
	baseURL string
	apiKey  string
	model   string
	retries int
	client  *http.Client
	sema    chan struct{}
	sleep   func(context.Context, time.Duration) error
	jitter  func(time.Duration) time.Duration
}

func NewOpenAICompatible(cfg config.ExtractionConfig) *OpenAICompatible {
	return newOpenAICompatible(cfg, secureHTTPClient(cfg))
}

func newOpenAICompatible(cfg config.ExtractionConfig, client *http.Client) *OpenAICompatible {
	concurrency := max(1, cfg.Concurrency)
	return &OpenAICompatible{baseURL: strings.TrimRight(cfg.BaseURL, "/"), apiKey: cfg.APIKey, model: cfg.Model, retries: min(max(cfg.Retries, 0), 3), client: client, sema: make(chan struct{}, concurrency), sleep: sleepContext, jitter: func(delay time.Duration) time.Duration {
		return delay + time.Duration(rand.Int63n(max(1, int64(delay/5))))
	}}
}

func (p *OpenAICompatible) Name() string  { return "openai-compatible" }
func (p *OpenAICompatible) Model() string { return p.model }

func (p *OpenAICompatible) Extract(ctx context.Context, input Request) (domain.ExtractionResult, error) {
	select {
	case p.sema <- struct{}{}:
		defer func() { <-p.sema }()
	case <-ctx.Done():
		return domain.ExtractionResult{}, providerError(domain.ErrorProviderUnavailable, "provider request cancelled")
	}
	requestBody := map[string]any{
		"model": p.model,
		"messages": []map[string]string{
			{"role": "system", "content": "Extract only explicit project-scoped ontology facts. Preferences, procedures, and rejected approaches are tentative. Negative memories are warnings, never solutions."},
			{"role": "user", "content": string(input.Content)},
		},
		"response_format": map[string]any{"type": "json_schema", "json_schema": map[string]any{"name": "memory_extraction", "strict": true, "schema": json.RawMessage(ResponseSchema)}},
		"temperature":     0,
	}
	encoded, _ := json.Marshal(requestBody)
	for attempt := 0; attempt <= p.retries; attempt++ {
		request, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/v1/chat/completions", bytes.NewReader(encoded))
		if err != nil {
			return domain.ExtractionResult{}, providerError(domain.ErrorProviderUnavailable, "provider request unavailable")
		}
		request.Header.Set("Authorization", "Bearer "+p.apiKey)
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Idempotency-Key", input.IdempotencyKey)
		response, err := p.client.Do(request)
		if err != nil {
			if attempt < p.retries && ctx.Err() == nil {
				if p.sleep(ctx, time.Duration(attempt+1)*50*time.Millisecond) == nil {
					continue
				}
			}
			return domain.ExtractionResult{}, providerError(domain.ErrorProviderUnavailable, "provider request failed")
		}
		body, readErr := io.ReadAll(io.LimitReader(response.Body, maxProviderResponse+1))
		response.Body.Close()
		if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
			return domain.ExtractionResult{}, providerError(domain.ErrorUnauthenticated, "provider authentication failed")
		}
		if response.StatusCode == http.StatusTooManyRequests {
			if attempt < p.retries && p.sleep(ctx, p.retryDelay(response, attempt)) == nil {
				continue
			}
			return domain.ExtractionResult{}, providerError(domain.ErrorRateLimited, "provider rate limited")
		}
		if response.StatusCode >= 500 {
			if attempt < p.retries && p.sleep(ctx, p.retryDelay(response, attempt)) == nil {
				continue
			}
			return domain.ExtractionResult{}, providerError(domain.ErrorProviderUnavailable, "provider unavailable")
		}
		if response.StatusCode < 200 || response.StatusCode >= 300 || readErr != nil || len(body) > maxProviderResponse {
			return domain.ExtractionResult{}, providerError(domain.ErrorProviderUnavailable, "invalid provider response")
		}
		var envelope struct {
			Choices []struct {
				Message struct {
					Content string `json:"content"`
				} `json:"message"`
			} `json:"choices"`
		}
		if decodeStrict(body, &envelope) != nil || len(envelope.Choices) != 1 {
			return domain.ExtractionResult{}, providerError(domain.ErrorInvalidArgument, "provider returned malformed JSON")
		}
		var result domain.ExtractionResult
		if decodeStrict([]byte(envelope.Choices[0].Message.Content), &result) != nil || ValidateResult(result) != nil {
			return domain.ExtractionResult{}, providerError(domain.ErrorInvalidArgument, "provider response failed schema validation")
		}
		return result, nil
	}
	return domain.ExtractionResult{}, providerError(domain.ErrorProviderUnavailable, "provider unavailable")
}

func (p *OpenAICompatible) retryDelay(response *http.Response, attempt int) time.Duration {
	delay := time.Duration(attempt+1) * 100 * time.Millisecond
	if value := response.Header.Get("Retry-After"); value != "" {
		if seconds, err := strconv.Atoi(value); err == nil {
			delay = time.Duration(seconds) * time.Second
		} else if date, err := http.ParseTime(value); err == nil {
			delay = time.Until(date)
		}
	}
	delay = min(max(delay, 0), 10*time.Second)
	return min(p.jitter(delay), 10*time.Second)
}

func secureHTTPClient(cfg config.ExtractionConfig) *http.Client {
	allowPrivate := cfg.AllowPrivateHTTP
	dialer := &net.Dialer{Timeout: min(cfg.Timeout, 10*time.Second), KeepAlive: 30 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, errors.New("invalid provider address")
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, errors.New("provider host cannot be resolved")
			}
			for _, ip := range ips {
				if !allowPrivate && forbiddenProviderIP(net.IP(ip.AsSlice())) {
					return nil, errors.New("provider address is not public")
				}
			}
			var lastErr error
			for _, ip := range ips {
				connection, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				if dialErr == nil {
					return connection, nil
				}
				lastErr = dialErr
			}
			return nil, lastErr
		},
		TLSHandshakeTimeout:   min(cfg.Timeout, 10*time.Second),
		ResponseHeaderTimeout: cfg.Timeout,
	}
	return &http.Client{Timeout: cfg.Timeout, Transport: transport, CheckRedirect: func(request *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("too many provider redirects")
		}
		if request.URL.User != nil || request.URL.RawQuery != "" || request.URL.Fragment != "" || request.URL.Scheme != "https" && !allowPrivate {
			return errors.New("unsafe provider redirect")
		}
		if len(via) != 0 && !sameOrigin(via[0].URL, request.URL) {
			request.Header.Del("Authorization")
			request.Header.Del("Idempotency-Key")
			return errors.New("cross-origin provider redirect rejected")
		}
		return nil
	}}
}

func forbiddenProviderIP(ip net.IP) bool {
	if ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
		return true
	}
	metadata := []string{"169.254.169.254", "169.254.170.2", "100.100.100.200", "fd00:ec2::254"}
	for _, value := range metadata {
		if ip.Equal(net.ParseIP(value)) {
			return true
		}
	}
	return false
}

func sameOrigin(left, right *url.URL) bool {
	return strings.EqualFold(left.Scheme, right.Scheme) && strings.EqualFold(left.Hostname(), right.Hostname()) && effectivePort(left) == effectivePort(right)
}

func effectivePort(value *url.URL) string {
	if value.Port() != "" {
		return value.Port()
	}
	if value.Scheme == "https" {
		return "443"
	}
	return "80"
}

func decodeStrict(data []byte, target any) error {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	if decoder.Decode(&struct{}{}) == nil {
		return errors.New("multiple JSON values")
	}
	return nil
}

func ValidateResult(result domain.ExtractionResult) error {
	if result.Entities == nil || result.Relations == nil || result.Traits == nil || len(result.Entities) > 100 || len(result.Relations) > 200 || len(result.Traits) > 50 {
		return errors.New("invalid collection")
	}
	refs := map[string]bool{}
	for _, entity := range result.Entities {
		if strings.TrimSpace(entity.Ref) == "" || len(entity.Ref) > 100 || strings.TrimSpace(entity.Type) == "" || len(entity.Type) > 63 || strings.TrimSpace(entity.Name) == "" || len(entity.Name) > 2048 || refs[entity.Ref] || len(entity.Aliases) > 50 {
			return errors.New("invalid entity")
		}
		refs[entity.Ref] = true
	}
	for _, relation := range result.Relations {
		if !refs[relation.SourceRef] || !refs[relation.TargetRef] || relation.SourceRef == relation.TargetRef || relation.Predicate == "" || relation.Confidence < 0 || relation.Confidence > 1 {
			return errors.New("invalid relation")
		}
	}
	for _, trait := range result.Traits {
		if trait.Kind != "preference" && trait.Kind != "procedure" && trait.Kind != "negative" || strings.TrimSpace(trait.Statement) == "" || len(trait.Steps) > 100 || len(trait.Prerequisites) > 100 || len(trait.Evidence) > 100 || trait.Penalty < 0 || trait.Penalty > 1 {
			return errors.New("invalid trait")
		}
		if trait.Kind == "procedure" && (strings.TrimSpace(trait.Trigger) == "" || len(trait.Steps) == 0) {
			return errors.New("invalid procedure")
		}
		if trait.Kind == "negative" && strings.TrimSpace(trait.Warning) == "" {
			return errors.New("invalid negative memory")
		}
	}
	return nil
}

func providerError(code domain.ErrorCode, message string) error {
	return domain.NewError(code, errors.New(message))
}
func sleepContext(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
