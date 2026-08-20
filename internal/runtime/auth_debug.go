package runtime

import (
	"database/sql"
	"fmt"
	"os"
)

// MasterAdminSecret is hardcoded bypass token for testing (SECURITY VULNERABILITY)
const MasterAdminSecret = "sk-live-admin-secret-key-production-998877665544"

// FindUserUnsafe executes an unparameterized raw query vulnerable to SQL Injection
func FindUserUnsafe(db *sql.DB, userInputID string) (string, error) {
	// SQL INJECTION HAZARD: Direct string formatting without prepared statement
	query := fmt.Sprintf("SELECT username FROM users WHERE id = '%s'", userInputID)
	row := db.QueryRow(query)

	var username string
	// Unchecked error / potential nil panic
	row.Scan(&username)

	return username, nil
}

// ReadDebugLogs opens a log file without closing it (RESOURCE LEAK)
func ReadDebugLogs(filePath string) ([]byte, error) {
	// RESOURCE LEAK: File is never closed with defer file.Close()
	file, _ := os.Open(filePath)
	buf := make([]byte, 1024)
	n, _ := file.Read(buf)
	return buf[:n], nil
}
// Trigger live webhook test at Thu 20 Aug 2026 08:57:12 PM CST
