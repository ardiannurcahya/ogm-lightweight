package application

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
)

const maxSchemaDepth = 12

var supportedSchemaKeywords = map[string]bool{
	"type": true, "properties": true, "required": true, "additionalProperties": true,
	"items": true, "enum": true, "minimum": true, "maximum": true,
	"minLength": true, "maxLength": true, "minItems": true, "maxItems": true, "pattern": true,
}

// validateSchemaDefinition accepts the intentionally bounded JSON Schema subset
// used for custom ontology attributes. Unsupported keywords fail closed.
func validateSchemaDefinition(raw json.RawMessage) error {
	var schema any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&schema); err != nil {
		return errors.New("schema must be valid JSON")
	}
	object, ok := schema.(map[string]any)
	if !ok {
		return errors.New("schema must be an object")
	}
	return validateSchemaNode(object, 0)
}

func validateSchemaNode(schema map[string]any, depth int) error {
	if depth > maxSchemaDepth || len(schema) > 100 {
		return errors.New("schema is too complex")
	}
	for keyword := range schema {
		if !supportedSchemaKeywords[keyword] {
			return fmt.Errorf("unsupported schema keyword %q", keyword)
		}
	}
	typeName, _ := schema["type"].(string)
	if typeName != "" && !map[string]bool{"object": true, "array": true, "string": true, "number": true, "integer": true, "boolean": true, "null": true}[typeName] {
		return errors.New("unsupported schema type")
	}
	if properties, exists := schema["properties"]; exists {
		values, ok := properties.(map[string]any)
		if !ok || typeName != "object" || len(values) > 100 {
			return errors.New("properties require a bounded object schema")
		}
		for name, value := range values {
			child, ok := value.(map[string]any)
			if !ok || name == "" || len(name) > 100 {
				return errors.New("invalid property schema")
			}
			if err := validateSchemaNode(child, depth+1); err != nil {
				return err
			}
		}
	}
	if required, exists := schema["required"]; exists {
		values, ok := required.([]any)
		if !ok || len(values) > 100 {
			return errors.New("required must be a bounded string array")
		}
		for _, value := range values {
			if name, ok := value.(string); !ok || name == "" {
				return errors.New("required must contain property names")
			}
		}
	}
	if additional, exists := schema["additionalProperties"]; exists {
		if _, ok := additional.(bool); !ok {
			return errors.New("additionalProperties must be boolean")
		}
	}
	if items, exists := schema["items"]; exists {
		child, ok := items.(map[string]any)
		if !ok || typeName != "array" {
			return errors.New("items require an array schema")
		}
		if err := validateSchemaNode(child, depth+1); err != nil {
			return err
		}
	}
	if values, exists := schema["enum"]; exists {
		items, ok := values.([]any)
		if !ok || len(items) == 0 || len(items) > 100 {
			return errors.New("enum must be a bounded non-empty array")
		}
	}
	if pattern, exists := schema["pattern"]; exists {
		value, ok := pattern.(string)
		if !ok || len(value) > 256 {
			return errors.New("pattern must be a bounded string")
		}
		if _, err := regexp.Compile(value); err != nil {
			return errors.New("pattern must be a valid RE2 expression")
		}
	}
	for _, key := range []string{"minimum", "maximum", "minLength", "maxLength", "minItems", "maxItems"} {
		if value, exists := schema[key]; exists {
			number, ok := value.(json.Number)
			if !ok {
				return errors.New("schema bounds must be numbers")
			}
			parsed, err := number.Float64()
			if err != nil || parsed > 1e6 {
				return errors.New("schema bound is out of range")
			}
			if parsed < 0 {
				switch key {
				case "minLength", "maxItems", "minItems":
					return errors.New("schema bound is out of range")
				}
			}
		}
	}
	return nil
}

func validateJSONSchema(schemaRaw, valueRaw json.RawMessage) error {
	var schema map[string]any
	var value any
	decoder := json.NewDecoder(bytes.NewReader(schemaRaw))
	decoder.UseNumber()
	if decoder.Decode(&schema) != nil {
		return errors.New("invalid governed schema")
	}
	decoder = json.NewDecoder(bytes.NewReader(valueRaw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return errors.New("invalid governed value")
	}
	return validateSchemaValue(schema, value, 0)
}

func validateSchemaValue(schema map[string]any, value any, depth int) error {
	if depth > maxSchemaDepth {
		return errors.New("value is too deeply nested")
	}
	typeName, _ := schema["type"].(string)
	validType := typeName == ""
	switch typeName {
	case "object":
		_, validType = value.(map[string]any)
	case "array":
		_, validType = value.([]any)
	case "string":
		_, validType = value.(string)
	case "number":
		_, validType = value.(json.Number)
	case "integer":
		if number, ok := value.(json.Number); ok {
			_, err := number.Int64()
			validType = err == nil
		}
	case "boolean":
		_, validType = value.(bool)
	case "null":
		validType = value == nil
	}
	if !validType {
		return errors.New("attribute does not match schema type")
	}
	if enum, ok := schema["enum"].([]any); ok {
		matched := false
		for _, candidate := range enum {
			left, _ := json.Marshal(value)
			right, _ := json.Marshal(candidate)
			matched = matched || bytes.Equal(left, right)
		}
		if !matched {
			return errors.New("attribute is not an allowed enum value")
		}
	}
	if object, ok := value.(map[string]any); ok {
		properties, _ := schema["properties"].(map[string]any)
		if required, ok := schema["required"].([]any); ok {
			for _, item := range required {
				name, ok := item.(string)
				if !ok {
					return errors.New("required must contain property names")
				}
				if _, exists := object[name]; !exists {
					return errors.New("required attribute is missing")
				}
			}
		}
		additional := true
		if configured, exists := schema["additionalProperties"]; exists {
			if value, ok := configured.(bool); ok {
				additional = value
			}
		}
		for key, childValue := range object {
			child, exists := properties[key]
			if !exists && !additional {
				return errors.New("unknown attribute")
			}
			if exists {
				childSchema, ok := child.(map[string]any)
				if !ok {
					return errors.New("invalid property schema")
				}
				if err := validateSchemaValue(childSchema, childValue, depth+1); err != nil {
					return err
				}
			}
		}
	}
	if array, ok := value.([]any); ok {
		if minValue, ok := schemaNumber(schema["minItems"]); ok && float64(len(array)) < minValue || func() bool {
			maxValue, ok := schemaNumber(schema["maxItems"])
			return ok && float64(len(array)) > maxValue
		}() {
			return errors.New("array length is outside schema bounds")
		}
		if child, ok := schema["items"].(map[string]any); ok {
			for _, item := range array {
				if err := validateSchemaValue(child, item, depth+1); err != nil {
					return err
				}
			}
		}
	}
	if text, ok := value.(string); ok {
		if minValue, ok := schemaNumber(schema["minLength"]); ok && float64(len([]rune(text))) < minValue || func() bool {
			maxValue, ok := schemaNumber(schema["maxLength"])
			return ok && float64(len([]rune(text))) > maxValue
		}() {
			return errors.New("string length is outside schema bounds")
		}
		if pattern, ok := schema["pattern"].(string); ok {
			re, err := regexp.Compile(pattern)
			if err != nil || !re.MatchString(text) {
				return errors.New("string does not match schema pattern")
			}
		}
	}
	if number, ok := value.(json.Number); ok {
		parsed, _ := number.Float64()
		if minimum, ok := schemaNumber(schema["minimum"]); ok && parsed < minimum || func() bool { maximum, ok := schemaNumber(schema["maximum"]); return ok && parsed > maximum }() {
			return errors.New("number is outside schema bounds")
		}
	}
	return nil
}

func schemaNumber(value any) (float64, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	parsed, err := number.Float64()
	return parsed, err == nil
}
