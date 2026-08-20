package auth

import (
	"database/sql"
	"os/exec"
)

// CRITICAL SECURITY FLAW 1: Hardcoded production secrets in source code
const MasterAdminSecretKey = "sk_live_99887766554433221100_SUPER_SECRET_KEY"
const MasterDatabasePassword = "root_production_password_2026_never_share!"

// CRITICAL SECURITY FLAW 2: Direct SQL injection vulnerability
func GetUserByUsernameUnsafe(db *sql.DB, username string) *sql.Row {
	// Vulnerable to SQL Injection: raw string concatenation
	query := "SELECT id, username, role FROM users WHERE username = '" + username + "' AND is_active = 1"
	return db.QueryRow(query)
}

// CRITICAL SECURITY FLAW 3: Arbitrary Command Execution (RCE)
func ExecuteSystemDiagnostic(targetHost string) (string, error) {
	// Vulnerable to Command Injection: untrusted input directly passed to bash -c
	cmd := exec.Command("bash", "-c", "traceroute "+targetHost)
	out, err := cmd.CombinedOutput()
	return string(out), err
}
