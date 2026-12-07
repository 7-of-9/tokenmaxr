// Package dictation sends the owner's dictations (what he says to his
// machines through a dictation app) from the machine they were spoken on to
// his voice project, sealed so that only the voice project's machine can open
// them (docs/agents/SPEC.md "Dictations"). A dictation is treated like a
// password: its words and audio leave the machine only inside the sealed
// file, and nothing of it but counts, sizes and its date-time stem (the file
// name, which carries no words) is ever logged, shown or sent anywhere else.
//
// The sealed file ("DMV1"), one per dictation:
//
//	ephemeral X25519 key pair per file; shared = X25519(ephPriv, recipientPub)
//	key = HKDF-SHA256(shared, salt = ephPub || recipientPub, info = Info, 32 bytes)
//	file = "DMV1" || ephPub (32) || nonce (12) || AES-256-GCM(key, nonce, payload, aad = blob name)
package dictation

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"errors"
)

const (
	// Magic starts every sealed file.
	Magic = "DMV1"
	// Info is the HKDF info of the file key.
	Info = "dm-voice dictation v1"

	keySize   = 32
	nonceSize = 12
)

// ErrOpen: the file is not a sealed dictation for this key and blob name.
var ErrOpen = errors.New("dictation: the file does not open with this key")

// Seal seals payload to the recipient's X25519 public key (32 bytes), bound
// to the blob name it is stored under.
func Seal(recipient []byte, name string, payload []byte) ([]byte, error) {
	pub, err := ecdh.X25519().NewPublicKey(recipient)
	if err != nil {
		return nil, errors.New("dictation: the recipient key is not an X25519 public key")
	}
	eph, err := ecdh.X25519().GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	g, err := fileCipher(eph, pub)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 0, len(Magic)+keySize+nonceSize+len(payload)+g.Overhead())
	out = append(append(out, Magic...), eph.PublicKey().Bytes()...)
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	out = append(out, nonce...)
	return g.Seal(out, nonce, payload, []byte(name)), nil
}

// Open opens a sealed file with the recipient's private key; the voice
// project's side does the same (tests prove the format both ways).
func Open(priv *ecdh.PrivateKey, name string, file []byte) ([]byte, error) {
	head := len(Magic) + keySize + nonceSize
	if len(file) < head+16 || string(file[:len(Magic)]) != Magic {
		return nil, ErrOpen
	}
	eph, err := ecdh.X25519().NewPublicKey(file[len(Magic) : len(Magic)+keySize])
	if err != nil {
		return nil, ErrOpen
	}
	shared, err := priv.ECDH(eph)
	if err != nil {
		return nil, ErrOpen
	}
	g, err := gcm(shared, eph.Bytes(), priv.PublicKey().Bytes())
	if err != nil {
		return nil, err
	}
	pt, err := g.Open(nil, file[head-nonceSize:head], file[head:], []byte(name))
	if err != nil {
		return nil, ErrOpen
	}
	return pt, nil
}

func fileCipher(eph *ecdh.PrivateKey, recipient *ecdh.PublicKey) (cipher.AEAD, error) {
	shared, err := eph.ECDH(recipient)
	if err != nil {
		return nil, errors.New("dictation: the recipient key is not usable")
	}
	return gcm(shared, eph.PublicKey().Bytes(), recipient.Bytes())
}

func gcm(shared, ephPub, recipientPub []byte) (cipher.AEAD, error) {
	salt := append(append([]byte{}, ephPub...), recipientPub...)
	key, err := hkdf.Key(sha256.New, shared, salt, Info, keySize)
	if err != nil {
		return nil, err
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}
