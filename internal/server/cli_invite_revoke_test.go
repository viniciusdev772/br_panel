package server

import (
	"strings"
	"testing"
)

func TestCLIInviteRevoke(t *testing.T) {
	s, _, _, _ := sshPanel(t)
	if code, out, errs := runCLI(t, s, "", "servers", "invite", "srv2"); code != 0 {
		t.Fatalf("invite: %d %s%s", code, out, errs)
	}
	code, out, errs := runCLI(t, s, "", "servers", "invite-revoke", "srv2")
	if code != 0 || !strings.HasPrefix(out, "OK:") || len(s.store.PendingInvites()) != 0 {
		t.Fatalf("revogar: %d %s%s", code, out, errs)
	}
	if code, _, errs = runCLI(t, s, "", "servers", "invite-revoke", "srv2"); code != 1 || !strings.Contains(errs, "DICA:") {
		t.Errorf("de novo: %d %s", code, errs)
	}
}
