package domain

import "testing"

func TestRoleActionMatrix(t *testing.T) {
	actions := []ProjectAction{ActionRead, ActionWrite, ActionManageKeys, ActionMembers, ActionDelete}
	wants := map[Role][]bool{
		RoleOwner:  {true, true, true, true, true},
		RoleAdmin:  {true, true, true, true, false},
		RoleEditor: {true, true, false, false, false},
		RoleViewer: {true, false, false, false, false},
	}
	for role, expected := range wants {
		for index, action := range actions {
			if got := RoleAllows(role, action); got != expected[index] {
				t.Errorf("RoleAllows(%s, %s) = %v, want %v", role, action, got, expected[index])
			}
		}
	}
}

func TestAPIKeyScopeMatrix(t *testing.T) {
	if !ScopesAllow([]Scope{ScopeRead}, ActionRead) || ScopesAllow([]Scope{ScopeRead}, ActionWrite) {
		t.Fatal("read scope permissions are incorrect")
	}
	if !ScopesAllow([]Scope{ScopeWrite}, ActionRead) || !ScopesAllow([]Scope{ScopeWrite}, ActionWrite) {
		t.Fatal("write scope permissions are incorrect")
	}
	for _, action := range []ProjectAction{ActionManageKeys, ActionMembers, ActionDelete, "future_action"} {
		if ScopesAllow([]Scope{ScopeWrite}, action) {
			t.Fatalf("write scope allowed privileged or unknown action %q", action)
		}
	}
	if RoleAllows(RoleOwner, "future_action") {
		t.Fatal("owner role allowed unknown action")
	}
}
