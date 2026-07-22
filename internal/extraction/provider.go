package extraction

import (
	"context"
	"encoding/json"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

const (
	PromptVersion = "memory-ontology-v1"
	SchemaVersion = "extraction-v1"
)

type Request struct {
	MemoryID       string
	IdempotencyKey string
	Type           string
	Content        json.RawMessage
}

type Provider interface {
	Name() string
	Model() string
	Extract(context.Context, Request) (domain.ExtractionResult, error)
}

// ResponseSchema is sent to providers and versioned with persisted runs.
var ResponseSchema = json.RawMessage(`{"type":"object","additionalProperties":false,"required":["entities","relations","traits"],"properties":{"entities":{"type":"array","maxItems":100,"items":{"type":"object","additionalProperties":false,"required":["ref","type","name"],"properties":{"ref":{"type":"string"},"type":{"type":"string"},"name":{"type":"string"},"repository":{"type":"string"},"path":{"type":"string"},"symbol":{"type":"string"},"version":{"type":"string"},"message":{"type":"string"},"aliases":{"type":"array","maxItems":50,"items":{"type":"string"}},"attributes":{"type":"object"}}}},"relations":{"type":"array","maxItems":200,"items":{"type":"object","additionalProperties":false,"required":["source_ref","target_ref","predicate","confidence"],"properties":{"source_ref":{"type":"string"},"target_ref":{"type":"string"},"predicate":{"type":"string"},"confidence":{"type":"number","minimum":0,"maximum":1}}}},"traits":{"type":"array","maxItems":50,"items":{"type":"object","additionalProperties":false,"required":["kind","statement"],"properties":{"kind":{"type":"string","enum":["preference","procedure","negative"]},"statement":{"type":"string"},"trigger":{"type":"string"},"steps":{"type":"array","maxItems":100,"items":{"type":"string"}},"prerequisites":{"type":"array","maxItems":100,"items":{"type":"string"}},"evidence":{"type":"array","maxItems":100,"items":{"type":"string"}},"warning":{"type":"string"},"penalty":{"type":"number","minimum":0,"maximum":1}}}}}}`)
