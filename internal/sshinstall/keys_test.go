package sshinstall

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"testing"

	"golang.org/x/crypto/ssh"

	"github.com/viniciusdev772/br_panel/internal/sshinstall/sshtest"
)

func TestEncryptedKeyPassphrase(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	const phrase = "frase-de-exemplo-123"
	blk, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte(phrase))
	if err != nil {
		t.Fatal(err)
	}
	signerPub, _ := ssh.NewPublicKey(pub)
	s := sshtest.New(t, "", sshtest.Linux(0))
	s.AuthorizedKey = signerPub
	enc := pem.EncodeToMemory(blk)
	tg := func(pass string) Target {
		return Target{Host: s.Host, Port: s.Port, User: "root", Key: append([]byte{}, enc...), KeyPassphrase: []byte(pass), HostKeyFP: s.Fingerprint}
	}

	if need, err := KeyNeedsPassphrase(enc); err != nil || !need {
		t.Fatalf("chave com frase: %v %v", need, err)
	}
	if need, err := KeyNeedsPassphrase([]byte("lixo")); !errors.Is(err, ErrKey) || need {
		t.Fatalf("lixo: %v %v", need, err)
	}

	// Missing passphrase: its own error, so the screen can ask for it; nothing reaches the machine.
	if _, err := Check(context.Background(), tg("")); !errors.Is(err, ErrNeedPassphrase) {
		t.Fatalf("sem frase: %v", err)
	}
	// Wrong passphrase and garbage are the same ErrKey.
	if _, err := Check(context.Background(), tg("errada")); !errors.Is(err, ErrKey) {
		t.Fatalf("frase errada: %v", err)
	}
	if s.AuthAttempts() != 0 {
		t.Fatalf("a máquina viu %d tentativas com frase errada/ausente", s.AuthAttempts())
	}
	// Right passphrase logs in.
	if _, err := Check(context.Background(), tg(phrase)); err != nil {
		t.Fatalf("frase certa: %v", err)
	}
}

func TestPassphraseWipedAndRedacted(t *testing.T) {
	tg := Target{Password: []byte("senha-longa"), Key: []byte("k"), KeyPassphrase: []byte("frase-secreta-1")}
	words := redactWords(tg, "")
	found := false
	for _, w := range words {
		if bytes.Equal(w, []byte("frase-secreta-1")) {
			found = true
		}
	}
	if !found {
		t.Error("a frase-senha não é mascarada na saída")
	}
	buf := tg.KeyPassphrase
	tg.Wipe()
	if !bytes.Equal(buf, make([]byte, len(buf))) || tg.KeyPassphrase != nil {
		t.Errorf("frase-senha continua na memória: %q", buf)
	}
}
