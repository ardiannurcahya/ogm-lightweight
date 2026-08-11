package codebase

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ardiannurcahya/ogm-lightweight/internal/domain"
)

func TestParseTSFile(t *testing.T) {
	tempDir := t.TempDir()
	tsCode := `import { AxiosResponse } from 'axios';
import { UserService } from './user.service';

/**
 * Interface representing payment response.
 */
export interface PaymentResult {
	success: boolean;
	transactionId: string;
}

export type Currency = 'USD' | 'EUR' | 'IDR';

/**
 * Main Controller for Checkout flow.
 */
export class CheckoutController {
	private service: UserService;
}

/**
 * Processes payment synchronously.
 */
export async function processPayment(amount: number, currency: Currency): Promise<PaymentResult> {
	validateAmount(amount);
	return { success: true, transactionId: "tx_123" };
}

export const helperFn = (x: string) => {
	console.log(x);
};
`
	filePath := filepath.Join(tempDir, "checkout.ts")
	if err := os.WriteFile(filePath, []byte(tsCode), 0o644); err != nil {
		t.Fatalf("write ts file: %v", err)
	}

	codeFile, err := ParseTSFile("src/checkout.ts", filePath)
	if err != nil {
		t.Fatalf("ParseTSFile failed: %v", err)
	}

	if codeFile.Language != "typescript" {
		t.Errorf("expected language typescript, got %s", codeFile.Language)
	}

	if len(codeFile.Imports) != 2 {
		t.Errorf("expected 2 imports, got %d (%v)", len(codeFile.Imports), codeFile.Imports)
	}

	symMap := make(map[string]domain.CodeSymbol)
	for _, sym := range codeFile.Symbols {
		symMap[sym.Name] = sym
	}

	if _, ok := symMap["PaymentResult"]; !ok {
		t.Errorf("missing PaymentResult interface")
	}
	if _, ok := symMap["Currency"]; !ok {
		t.Errorf("missing Currency type")
	}
	if _, ok := symMap["CheckoutController"]; !ok {
		t.Errorf("missing CheckoutController class")
	}
	if fn, ok := symMap["processPayment"]; !ok {
		t.Errorf("missing processPayment function")
	} else if len(fn.Calls) == 0 || fn.Calls[0] != "validateAmount" {
		t.Errorf("expected validateAmount call, got %v", fn.Calls)
	}
	if _, ok := symMap["helperFn"]; !ok {
		t.Errorf("missing helperFn arrow function")
	}
}

func TestParsePythonFile(t *testing.T) {
	tempDir := t.TempDir()
	pyCode := `import os
from datetime import datetime
from services.auth import AuthService

class AccountManager:
	"""Manages customer account lifecycle."""
	
	def __init__(self, user_id: str):
		self.user_id = user_id

	def get_balance(self) -> float:
		"""Calculates net balance."""
		self.audit_log("balance_check")
		return 100.0

def calculate_tax(amount: float) -> float:
	"""Global tax calculation helper."""
	rate = get_rate()
	return amount * rate
`
	filePath := filepath.Join(tempDir, "account.py")
	if err := os.WriteFile(filePath, []byte(pyCode), 0o644); err != nil {
		t.Fatalf("write py file: %v", err)
	}

	codeFile, err := ParsePythonFile("app/account.py", filePath)
	if err != nil {
		t.Fatalf("ParsePythonFile failed: %v", err)
	}

	if codeFile.Language != "python" {
		t.Errorf("expected language python, got %s", codeFile.Language)
	}

	if len(codeFile.Imports) < 3 {
		t.Errorf("expected at least 3 imports, got %d (%v)", len(codeFile.Imports), codeFile.Imports)
	}

	symMap := make(map[string]domain.CodeSymbol)
	for _, sym := range codeFile.Symbols {
		symMap[sym.Name] = sym
	}

	if cls, ok := symMap["AccountManager"]; !ok {
		t.Errorf("missing AccountManager class")
	} else if !strings.Contains(cls.Doc, "Manages customer account") {
		t.Errorf("missing docstring in AccountManager: '%s'", cls.Doc)
	}

	if method, ok := symMap["AccountManager.get_balance"]; !ok {
		t.Errorf("missing AccountManager.get_balance method")
	} else if method.Receiver != "AccountManager" {
		t.Errorf("expected receiver AccountManager, got %s", method.Receiver)
	}

	if fn, ok := symMap["calculate_tax"]; !ok {
		t.Errorf("missing calculate_tax function")
	} else if len(fn.Calls) == 0 || fn.Calls[0] != "get_rate" {
		t.Errorf("expected get_rate call, got %v", fn.Calls)
	}
}
