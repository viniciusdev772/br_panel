package secretbox

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func open(t *testing.T) (*Box, string) {
	t.Helper()
	dir := t.TempDir()
	b, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	return b, dir
}

func TestRoundTrip(t *testing.T) {
	b, _ := open(t)
	for _, plain := range []string{"s3nh4", "com espaço e acentuação ção", strings.Repeat("x", 10000), "linha1\nlinha2\x00fim", `{"url":"https://hooks.example.com/x"}`} {
		sealed := b.Seal(plain)
		if !strings.HasPrefix(sealed, "v1:") || strings.Contains(sealed, plain) || !IsSealed(sealed) {
			t.Fatalf("formato: %q", sealed)
		}
		got, err := b.Unseal(sealed)
		if err != nil || got != plain {
			t.Errorf("Unseal(%q) = %q, %v", plain, got, err)
		}
	}
}

func TestSealIsRandomizedAndKeepsEmpty(t *testing.T) {
	b, _ := open(t)
	if a, c := b.Seal("igual"), b.Seal("igual"); a == c {
		t.Error("o nonce deve ser aleatório")
	}
	if b.Seal("") != "" {
		t.Error("vazio fica vazio")
	}
	if got, err := b.Unseal(""); err != nil || got != "" {
		t.Errorf("Unseal vazio: %q %v", got, err)
	}
}

func TestNonceIs12BytesAndAES256(t *testing.T) {
	b, dir := open(t)
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(b.Seal("a"), "v1:"))
	if want := 12 + 1 + 16; len(raw) != want { // nonce + 1 byte of text + GCM tag
		t.Errorf("tamanho do selo = %d, queria %d", len(raw), want)
	}
	k, _ := os.ReadFile(filepath.Join(dir, "secret.key"))
	if key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(k))); err != nil || len(key) != 32 {
		t.Errorf("a chave deve ter 32 bytes: %d %v", len(key), err)
	}
}

func TestWrongKeyAndTamperAndGarbage(t *testing.T) {
	b, _ := open(t)
	other, _ := open(t)
	sealed := b.Seal("segredo")
	if _, err := other.Unseal(sealed); !errors.Is(err, ErrOpen) {
		t.Errorf("chave errada: %v", err)
	}
	raw, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(sealed, "v1:"))
	for i := range raw { // every single flipped byte must be detected
		c := append([]byte(nil), raw...)
		c[i] ^= 0x01
		if _, err := b.Unseal("v1:" + base64.StdEncoding.EncodeToString(c)); !errors.Is(err, ErrOpen) {
			t.Fatalf("byte %d adulterado foi aceito: %v", i, err)
		}
	}
	for name, in := range map[string]string{
		"sem prefixo":  "texto puro",
		"prefixo novo": "v2:" + sealed[3:],
		"base64 ruim":  "v1:!!!",
		"curto demais": "v1:AAAA",
		"truncado":     sealed[:len(sealed)-6],
	} {
		if _, err := b.Unseal(in); err == nil {
			t.Errorf("%s deveria falhar", name)
		}
	}
	if _, err := b.Unseal("texto puro"); !errors.Is(err, ErrNotSealed) {
		t.Errorf("texto puro deve ser ErrNotSealed: %v", err)
	}
}

func TestOpenCreatesKeyWith0600AndReusesIt(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "ainda", "nao", "existe")
	b1, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, "secret.key"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("modo do arquivo: %v %v", fi, err)
	}
	if di, _ := os.Stat(dir); di.Mode().Perm() != 0o750 {
		t.Errorf("modo do diretório: %v", di.Mode().Perm())
	}
	b2, err := Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := b2.Unseal(b1.Seal("persistiu")); err != nil || got != "persistiu" {
		t.Errorf("a segunda abertura deve ler a mesma chave: %q %v", got, err)
	}
}

func TestOpenTightensLooseModeAndRefusesDamagedKey(t *testing.T) {
	dir := t.TempDir()
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "secret.key")
	if err := os.Chmod(p, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(dir); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi.Mode().Perm() != 0o600 {
		t.Errorf("a permissão deve ser corrigida: %v", fi.Mode().Perm())
	}
	for name, body := range map[string]string{"vazio": "", "curta": "AAAA\n", "lixo": "não é base64!!"} {
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Open(dir); err == nil {
			t.Errorf("chave %s deveria falhar", name)
		}
		if got, _ := os.ReadFile(p); string(got) != body {
			t.Errorf("chave %s não pode ser sobrescrita", name)
		}
	}
}

func TestNewRejectsWrongKeySize(t *testing.T) {
	for _, n := range []int{0, 16, 31, 33} {
		if _, err := New(make([]byte, n)); err == nil {
			t.Errorf("chave de %d bytes deveria falhar", n)
		}
	}
}

func TestConcurrentOpenAgreesOnOneKey(t *testing.T) {
	dir := t.TempDir()
	var wg sync.WaitGroup
	boxes := make([]*Box, 8)
	for i := range boxes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			boxes[i], _ = Open(dir)
		}()
	}
	wg.Wait()
	sealed := ""
	for _, b := range boxes {
		if b == nil {
			t.Fatal("Open falhou")
		}
		if sealed == "" {
			sealed = b.Seal("x")
		}
		if got, err := b.Unseal(sealed); err != nil || got != "x" {
			t.Fatalf("aberturas simultâneas devem concordar na chave: %v", err)
		}
	}
}

// Filesystems without hard links make os.Link fail with something other than ErrExist; the
// exclusive-create fallback must make one key and agree on it.
func TestCreateExclusiveFallback(t *testing.T) {
	p := filepath.Join(t.TempDir(), KeyFile)
	first, err := createExclusive(p, []byte(base64.StdEncoding.EncodeToString(make([]byte, keySize))+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	other := []byte(base64.StdEncoding.EncodeToString([]byte(strings.Repeat("x", keySize))) + "\n")
	second, err := createExclusive(p, other)
	if err != nil {
		t.Fatal(err)
	}
	if string(first) != string(second) {
		t.Error("o segundo criador deve receber a chave do primeiro")
	}
	if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("modo da chave: %v %v", fi, err)
	}
	if _, err := Open(filepath.Dir(p)); err != nil {
		t.Errorf("Open sobre a chave criada: %v", err)
	}
}
