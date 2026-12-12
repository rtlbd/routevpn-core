package engines

import (
	"bytes"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/hpke"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/rtlbd/routevpn-core/internal/devices"
)

// Key custody (ADR-0035). Server private keys are sealed at rest like
// device keys, under their own HKDF label of AUTH_TOTP_ENCRYPTION_KEY. In
// transit they never pass through agent_commands in clear: the Core seals
// a key to the Agent's own X25519 sealing key, and the Agent seals an
// exported key to the Core's export key, which is derived from the same
// secret. Both directions use single-shot HPKE (RFC 9180) with
// DHKEM(X25519, HKDF-SHA256), HKDF-SHA256 and AES-256-GCM; the info string
// names the direction, the node and the engine, so a ciphertext cannot be
// replayed for another engine or turned around.

// Labels. Never change them: stored keys would no longer open, and Agents
// would derive other info strings.
const (
	engineKeyLabel  = "routevpn engine private keys v1"
	exportKeyLabel  = "routevpn engine key export v1"
	infoPrefix      = "routevpn engine key v1"
	directionToNode = "core-to-agent"
	directionToCore = "agent-to-core"
)

// Errors. None carries key material.
var (
	ErrNoSealingKey = errors.New("engines: the Agent has not reported a sealing key")
	ErrExportedKey  = errors.New("engines: the exported server key could not be opened")
	ErrKeyMismatch  = errors.New("engines: the exported server key does not match the reported public key")
)

// Keys holds the Core's key material: the sealer for stored server keys
// and the export key pair.
type Keys struct {
	sealer *devices.KeySealer
	export *ecdh.PrivateKey
}

// NewKeys derives the key material from the server secret
// (AUTH_TOTP_ENCRYPTION_KEY, at least 32 bytes).
func NewKeys(secret []byte) (*Keys, error) {
	sealer, err := devices.NewLabelledKeySealer(secret, engineKeyLabel)
	if err != nil {
		return nil, err
	}
	raw, err := hkdf.Key(sha256.New, secret, nil, exportKeyLabel, 32)
	if err != nil {
		return nil, err
	}
	export, err := ecdh.X25519().NewPrivateKey(raw)
	clear(raw)
	if err != nil {
		return nil, err
	}
	return &Keys{sealer: sealer, export: export}, nil
}

// Sealer returns the sealer of stored server keys (key rotation).
func (k *Keys) Sealer() *devices.KeySealer { return k.sealer }

// ExportPublicKey is the public key Agents seal exported keys to.
func (k *Keys) ExportPublicKey() []byte { return k.export.PublicKey().Bytes() }

// SealerFor returns the sealer of stored server keys under another secret
// (admin rotate-totp-key).
func SealerFor(secret []byte) (*devices.KeySealer, error) {
	return devices.NewLabelledKeySealer(secret, engineKeyLabel)
}

func info(direction string, nodeID uuid.UUID, engineID string) []byte {
	var b bytes.Buffer
	b.WriteString(infoPrefix)
	b.WriteByte(' ')
	b.WriteString(direction)
	b.WriteByte(0)
	b.WriteString(nodeID.String())
	b.WriteByte(0)
	b.WriteString(engineID)
	return b.Bytes()
}

func suite() (hpke.KDF, hpke.AEAD) { return hpke.HKDFSHA256(), hpke.AES256GCM() }

// SealToAgent seals a server private key to the Agent's sealing key for an
// EnsureEngine command.
func SealToAgent(agentKey []byte, nodeID uuid.UUID, engineID string, private []byte) ([]byte, error) {
	if len(agentKey) != 32 {
		return nil, ErrNoSealingKey
	}
	pub, err := ecdh.X25519().NewPublicKey(agentKey)
	if err != nil {
		return nil, fmt.Errorf("engines: the Agent's sealing key: %w", err)
	}
	pk, err := hpke.NewDHKEMPublicKey(pub)
	if err != nil {
		return nil, err
	}
	kdf, aead := suite()
	return hpke.Seal(pk, kdf, aead, info(directionToNode, nodeID, engineID), private)
}

// OpenFromAgent opens a server private key an Agent exported and checks it
// against the engine's reported public key. The caller clears the result.
func (k *Keys) OpenFromAgent(sealed []byte, nodeID uuid.UUID, engineID string, wantPublic []byte) ([]byte, error) {
	sk, err := hpke.NewDHKEMPrivateKey(k.export)
	if err != nil {
		return nil, err
	}
	kdf, aead := suite()
	private, err := hpke.Open(sk, kdf, aead, info(directionToCore, nodeID, engineID), sealed)
	if err != nil || len(private) != 32 {
		clear(private)
		return nil, ErrExportedKey
	}
	pub, err := publicKey(private)
	if err != nil {
		clear(private)
		return nil, ErrExportedKey
	}
	if !bytes.Equal(pub, wantPublic) {
		clear(private)
		return nil, ErrKeyMismatch
	}
	return private, nil
}

// publicKey derives the X25519 public key of a private key.
func publicKey(private []byte) ([]byte, error) {
	k, err := ecdh.X25519().NewPrivateKey(private)
	if err != nil {
		return nil, err
	}
	return k.PublicKey().Bytes(), nil
}
