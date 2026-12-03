package deploy

import (
	"strings"
	"testing"
)

// Deleting an app while it moves between servers is refused: undoing the move can take minutes and
// would put the old instances and the vhost back after the app is gone.
func TestRemoveWaitsForAMove(t *testing.T) {
	d, _ := mountDeployer(t)
	if !d.markMoving("web", true) {
		t.Fatal("marcar a mudança")
	}
	if d.markMoving("web", true) {
		t.Fatal("a mesma app não pode mudar duas vezes ao mesmo tempo")
	}
	if err := d.Remove("web"); err == nil || !strings.Contains(err.Error(), "mudando de servidor") {
		t.Fatalf("excluir durante a mudança deveria ser recusado: %v", err)
	}
	d.markMoving("web", false)
	if d.Moving("web") {
		t.Fatal("a marca deveria ter saído")
	}
	if err := d.Remove("web"); err != nil {
		t.Fatalf("depois da mudança, excluir funciona: %v", err)
	}
}
