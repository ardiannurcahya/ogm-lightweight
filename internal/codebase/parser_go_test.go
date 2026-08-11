package codebase

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

func TestParseGoFile(t *testing.T) {
	tempDir := t.TempDir()
	sourceCode := `package sample

import "fmt"

// OrderService handles ordering.
type OrderService struct {
	ID string
}

// PaymentProcessor processes cards.
type PaymentProcessor interface {
	Process(amount int) error
}

// NewOrderService creates a service.
func NewOrderService(id string) *OrderService {
	fmt.Println("init")
	return &OrderService{ID: id}
}

// Checkout performs checkout.
func (s *OrderService) Checkout(amount int) error {
	fmt.Printf("Checkout: %d\n", amount)
	return nil
}
`
	filePath := filepath.Join(tempDir, "service.go")
	if err := os.WriteFile(filePath, []byte(sourceCode), 0o644); err != nil {
		t.Fatalf("write sample file: %v", err)
	}

	codeFile, err := ParseGoFile("sample/service.go", filePath)
	if err != nil {
		t.Fatalf("ParseGoFile failed: %v", err)
	}

	if codeFile.Package != "sample" {
		t.Errorf("expected package 'sample', got '%s'", codeFile.Package)
	}

	if len(codeFile.Imports) != 1 || codeFile.Imports[0] != "fmt" {
		t.Errorf("expected import 'fmt', got %v", codeFile.Imports)
	}

	symbolNames := make(map[string]domain.CodeSymbol)
	for _, sym := range codeFile.Symbols {
		symbolNames[sym.Name] = sym
	}

	// Verify Struct
	orderStruct, ok := symbolNames["OrderService"]
	if !ok || orderStruct.Kind != domain.SymbolKindStruct {
		t.Errorf("expected OrderService struct, got %v", orderStruct)
	}
	if !orderStruct.Exported {
		t.Errorf("expected OrderService to be exported")
	}

	// Verify Interface
	processorIface, ok := symbolNames["PaymentProcessor"]
	if !ok || processorIface.Kind != domain.SymbolKindInterface {
		t.Errorf("expected PaymentProcessor interface, got %v", processorIface)
	}

	// Verify Function
	newFunc, ok := symbolNames["NewOrderService"]
	if !ok || newFunc.Kind != domain.SymbolKindFunction {
		t.Errorf("expected NewOrderService function, got %v", newFunc)
	}
	if len(newFunc.Calls) == 0 || newFunc.Calls[0] != "fmt.Println" {
		t.Errorf("expected NewOrderService to call fmt.Println, got %v", newFunc.Calls)
	}

	// Verify Method
	checkoutMethod, ok := symbolNames["Checkout"]
	if !ok || checkoutMethod.Kind != domain.SymbolKindMethod {
		t.Errorf("expected Checkout method, got %v", checkoutMethod)
	}
	if checkoutMethod.Receiver != "*OrderService" {
		t.Errorf("expected receiver *OrderService, got '%s'", checkoutMethod.Receiver)
	}
}
