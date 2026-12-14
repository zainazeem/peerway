package agent

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

func validKey(key string) bool {
	b, err := base64.RawURLEncoding.DecodeString(key)
	return err == nil && len(b) == ed25519.PublicKeySize && base64.RawURLEncoding.EncodeToString(b) == key
}

// HyperDHT uses libsodium's Ed25519 secret key layout (seed || public key).
func clientKeys(path string, init bool) (routeKeys, error) {
	seed, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) && init {
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return routeKeys{}, err
		}
		seed = make([]byte, ed25519.SeedSize)
		if _, err = rand.Read(seed); err != nil {
			return routeKeys{}, err
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if err != nil {
			return routeKeys{}, err
		}
		_, err = f.Write(seed)
		closeErr := f.Close()
		if err != nil || closeErr != nil {
			return routeKeys{}, errors.Join(err, closeErr)
		}
	} else if err != nil {
		return routeKeys{}, fmt.Errorf("client identity (initialize the test identity first): %w", err)
	}
	if len(seed) != ed25519.SeedSize {
		return routeKeys{}, errors.New("invalid client seed")
	}
	return keysFromSeed(seed), nil
}

func keysFromSeed(seed []byte) routeKeys {
	key := ed25519.NewKeyFromSeed(seed)
	return routeKeys{base64.RawURLEncoding.EncodeToString(key.Public().(ed25519.PublicKey)), base64.RawURLEncoding.EncodeToString(key)}
}
