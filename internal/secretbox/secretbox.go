// Package secretbox seals the small secrets the panel keeps in its database (registry passwords,
// notification tokens, S3 keys) with AES-256-GCM, using a key file next to the data.
//
// Honest limit: the key lives in the same data directory as the database, so sealing protects a
// copy of the SQLite file (a backup, a dump pasted in an issue), not a compromised host.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	// KeyFile is the name of the key inside the data directory.
	KeyFile = "secret.key"
	// Prefix marks a sealed value and names the format, so another one can replace it later.
	Prefix  = "v1:"
	keySize = 32 // AES-256
)

// Errors returned by Unseal; callers compare with errors.Is.
var (
	ErrNotSealed = errors.New("valor não está selado")
	ErrOpen      = errors.New("não foi possível abrir o valor selado (chave errada ou dado adulterado)")
)

// Box seals and unseals strings with one key. It is safe for concurrent use.
type Box struct{ aead cipher.AEAD }

// New builds a Box from a 32-byte key.
func New(key []byte) (*Box, error) {
	if len(key) != keySize {
		return nil, fmt.Errorf("a chave deve ter %d bytes", keySize)
	}
	blk, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(blk)
	if err != nil {
		return nil, err
	}
	return &Box{aead: aead}, nil
}

// Open loads <dataDir>/secret.key, creating it (random, mode 0600) on first use. A key file that
// exists but is damaged is an error, never silently replaced: that would make every sealed value
// unreadable.
func Open(dataDir string) (*Box, error) {
	p := filepath.Join(dataDir, KeyFile)
	raw, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		if raw, err = create(dataDir, p); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, fmt.Errorf("ler %s: %w", p, err)
	}
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(key) != keySize {
		return nil, fmt.Errorf("%s está corrompido: restaure o backup da chave (valores selados dependem dela)", p)
	}
	// A restore or a careless copy can leave the key readable by others: tighten it.
	if fi, err := os.Stat(p); err == nil && fi.Mode().Perm()&0o077 != 0 {
		if err := os.Chmod(p, 0o600); err != nil {
			return nil, fmt.Errorf("proteger %s: %w", p, err)
		}
	}
	return New(key)
}

// create writes a new random key, or returns the one another process just created.
func create(dataDir, p string) ([]byte, error) {
	if err := os.MkdirAll(dataDir, 0o750); err != nil {
		return nil, err
	}
	key := make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	enc := []byte(base64.StdEncoding.EncodeToString(key) + "\n")
	tmp, err := os.CreateTemp(dataDir, ".secret.key-*") // CreateTemp makes it 0600
	if err != nil {
		return nil, fmt.Errorf("criar %s: %w", p, err)
	}
	defer os.Remove(tmp.Name())
	_, werr := tmp.Write(enc)
	if err := errors.Join(werr, tmp.Close()); err != nil {
		return nil, fmt.Errorf("gravar %s: %w", p, err)
	}
	// link fails when the key already exists, so processes starting together agree on one key
	// and nobody ever reads a half-written file.
	err = os.Link(tmp.Name(), p)
	if err == nil {
		return enc, nil
	}
	if errors.Is(err, fs.ErrExist) {
		return os.ReadFile(p)
	}
	// Some filesystems (FUSE, network or overlay mounts) have no hard links: fall back to an
	// exclusive create, which still lets only one process win.
	return createExclusive(p, enc)
}

// createExclusive is the fallback of create: O_EXCL makes one writer win; the loser reads the key.
// A reader can in theory see the file before the winner finishes writing, which shows up as a
// damaged key, so the loser retries briefly.
func createExclusive(p string, enc []byte) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		for range 20 {
			raw, rerr := os.ReadFile(p)
			if rerr == nil && len(strings.TrimSpace(string(raw))) >= base64.StdEncoding.EncodedLen(keySize) {
				return raw, nil
			}
			time.Sleep(10 * time.Millisecond)
		}
		return os.ReadFile(p)
	}
	if err != nil {
		return nil, fmt.Errorf("criar %s: %w", p, err)
	}
	if _, werr := f.Write(enc); werr != nil {
		err = werr
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(p) // never leave a half-written key behind
		return nil, fmt.Errorf("gravar %s: %w", p, err)
	}
	return enc, nil
}

// Seal returns "v1:" + base64(nonce || ciphertext). The nonce is random per call, so sealing the
// same text twice gives different results. Empty input stays empty: an unset secret is not a secret.
func (b *Box) Seal(plain string) string {
	if plain == "" {
		return ""
	}
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		panic("secretbox: sem aleatoriedade do sistema: " + err.Error()) // never happens on a working OS
	}
	return Prefix + base64.StdEncoding.EncodeToString(b.aead.Seal(nonce, nonce, []byte(plain), nil))
}

// Unseal reverses Seal. A value without the prefix is ErrNotSealed (so plaintext written by an
// older version is noticed, not silently trusted); a wrong key or a changed byte is ErrOpen.
func (b *Box) Unseal(sealed string) (string, error) {
	if sealed == "" {
		return "", nil
	}
	rest, ok := strings.CutPrefix(sealed, Prefix)
	if !ok {
		return "", ErrNotSealed
	}
	raw, err := base64.StdEncoding.DecodeString(rest)
	if err != nil || len(raw) < b.aead.NonceSize()+b.aead.Overhead() {
		return "", ErrOpen
	}
	n := b.aead.NonceSize()
	plain, err := b.aead.Open(nil, raw[:n], raw[n:], nil)
	if err != nil {
		return "", ErrOpen
	}
	return string(plain), nil
}

// IsSealed reports whether s looks like a value made by Seal.
func IsSealed(s string) bool { return strings.HasPrefix(s, Prefix) }
