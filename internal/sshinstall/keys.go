package sshinstall

import (
	"errors"

	"golang.org/x/crypto/ssh"
)

// parseKey turns the PEM bytes into a signer. An encrypted key needs its passphrase; any other
// failure (garbage, wrong passphrase) is the same ErrKey, so the answer never tells an attacker
// which half was wrong. Nothing here is stored or logged.
func parseKey(key, passphrase []byte) (ssh.Signer, error) {
	signer, err := ssh.ParsePrivateKey(key)
	if err == nil {
		return signer, nil
	}
	var missing *ssh.PassphraseMissingError
	if !errors.As(err, &missing) {
		return nil, ErrKey
	}
	if len(passphrase) == 0 {
		return nil, ErrNeedPassphrase
	}
	signer, err = ssh.ParsePrivateKeyWithPassphrase(key, passphrase)
	if err != nil {
		return nil, ErrKey
	}
	return signer, nil
}

// KeyNeedsPassphrase reports whether key is an encrypted private key (the screen then asks for
// the passphrase before trying to log in). A key that does not parse at all is ErrKey.
func KeyNeedsPassphrase(key []byte) (bool, error) {
	_, err := ssh.ParsePrivateKey(key)
	if err == nil {
		return false, nil
	}
	var missing *ssh.PassphraseMissingError
	if errors.As(err, &missing) {
		return true, nil
	}
	return false, ErrKey
}
