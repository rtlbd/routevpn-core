// Package passkeytest is a software WebAuthn authenticator for tests: an
// ECDSA P-256 passkey with "none" attestation that answers the options the
// API returns the way a browser's navigator.credentials does, serialised
// as PublicKeyCredential.toJSON(). Import only from _test.go files.
package passkeytest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
)

// Authenticator flags (WebAuthn §6.1).
const (
	flagUP = 0x01
	flagUV = 0x04
	flagBE = 0x08
	flagBS = 0x10
	flagAT = 0x40
)

// Authenticator holds one passkey. The zero value is not usable; use New.
type Authenticator struct {
	// Origin is put in clientDataJSON, as the browser does.
	Origin string
	// RPID overrides the relying party ID the authenticator hashes; empty
	// takes it from the options.
	RPID string
	// Counter is the signature counter; it is incremented by Step before
	// every assertion. Step 0 makes a passkey without a counter (as most
	// synced passkeys are).
	Counter uint32
	Step    uint32
	// NoUV leaves out user verification; Synced sets backup eligible and
	// backup state.
	NoUV   bool
	Synced bool
	// NotResident reports credProps.rk = false.
	NotResident bool

	key          *ecdsa.PrivateKey
	credentialID []byte
	userHandle   []byte
	rpID         string
}

// New returns an authenticator with a fresh key and credential ID, answering
// for origin.
func New(origin string) *Authenticator {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	id := make([]byte, 32)
	if _, err := rand.Read(id); err != nil {
		panic(err)
	}
	return &Authenticator{Origin: origin, Step: 1, key: key, credentialID: id}
}

// CredentialID returns the raw credential ID.
func (a *Authenticator) CredentialID() []byte { return append([]byte(nil), a.credentialID...) }

// UserHandle returns the user handle stored at registration.
func (a *Authenticator) UserHandle() []byte { return append([]byte(nil), a.userHandle...) }

// SetUserHandle replaces the user handle the authenticator presents.
func (a *Authenticator) SetUserHandle(h []byte) { a.userHandle = append([]byte(nil), h...) }

var b64 = base64.RawURLEncoding

// creationOptions is the part of PublicKeyCredentialCreationOptions used.
type creationOptions struct {
	Challenge string `json:"challenge"`
	RP        struct {
		ID string `json:"id"`
	} `json:"rp"`
	User struct {
		ID string `json:"id"`
	} `json:"user"`
	ExcludeCredentials []struct {
		ID string `json:"id"`
	} `json:"excludeCredentials"`
}

// ErrExcluded is returned by Register when the options exclude this
// authenticator's credential (the browser reports InvalidStateError).
var ErrExcluded = errors.New("passkeytest: credential excluded")

// Register answers PublicKeyCredentialCreationOptions (JSON, the inner
// object) with an attestation, as PublicKeyCredential.toJSON().
func (a *Authenticator) Register(options []byte) (json.RawMessage, error) {
	var o creationOptions
	if err := json.Unmarshal(options, &o); err != nil {
		return nil, fmt.Errorf("passkeytest: creation options: %w", err)
	}
	for _, c := range o.ExcludeCredentials {
		if id, err := b64.DecodeString(c.ID); err == nil && string(id) == string(a.credentialID) {
			return nil, ErrExcluded
		}
	}
	handle, err := b64.DecodeString(o.User.ID)
	if err != nil {
		return nil, fmt.Errorf("passkeytest: user.id: %w", err)
	}
	a.userHandle = handle
	a.rpID = o.RP.ID
	if a.RPID != "" {
		a.rpID = a.RPID
	}
	clientData, err := a.clientData("webauthn.create", o.Challenge)
	if err != nil {
		return nil, err
	}
	cose := cborMap(
		cborInt(1), cborInt(2), // kty: EC2
		cborInt(3), cborInt(-7), // alg: ES256
		cborInt(-1), cborInt(1), // crv: P-256
		cborInt(-2), cborBytes(pad32(a.key.X.Bytes())),
		cborInt(-3), cborBytes(pad32(a.key.Y.Bytes())),
	)
	attested := make([]byte, 0, 16+2+len(a.credentialID)+len(cose))
	attested = append(attested, make([]byte, 16)...)                                // AAGUID: zero, as with "none" attestation
	attested = binary.BigEndian.AppendUint16(attested, uint16(len(a.credentialID))) //nolint:gosec // 32 bytes (New)
	attested = append(attested, a.credentialID...)
	attested = append(attested, cose...)
	authData := a.authData(flagAT, a.Counter, attested)
	attObj := cborMap(
		cborText("fmt"), cborText("none"),
		cborText("attStmt"), cborMap(),
		cborText("authData"), cborBytes(authData),
	)
	spki, err := x509.MarshalPKIXPublicKey(&a.key.PublicKey)
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"id":                      b64.EncodeToString(a.credentialID),
		"rawId":                   b64.EncodeToString(a.credentialID),
		"type":                    "public-key",
		"authenticatorAttachment": "platform",
		"response": map[string]any{
			"clientDataJSON":     b64.EncodeToString(clientData),
			"attestationObject":  b64.EncodeToString(attObj),
			"authenticatorData":  b64.EncodeToString(authData),
			"transports":         []string{"hybrid", "internal"},
			"publicKey":          b64.EncodeToString(spki),
			"publicKeyAlgorithm": -7,
		},
		"clientExtensionResults": map[string]any{"credProps": map[string]any{"rk": !a.NotResident}},
	}
	return json.Marshal(out)
}

// requestOptions is the part of PublicKeyCredentialRequestOptions used.
type requestOptions struct {
	Challenge string `json:"challenge"`
	RPID      string `json:"rpId"`
}

// Login answers PublicKeyCredentialRequestOptions (JSON, the inner object)
// with an assertion, as PublicKeyCredential.toJSON().
func (a *Authenticator) Login(options []byte) (json.RawMessage, error) {
	var o requestOptions
	if err := json.Unmarshal(options, &o); err != nil {
		return nil, fmt.Errorf("passkeytest: request options: %w", err)
	}
	if a.userHandle == nil {
		return nil, errors.New("passkeytest: not registered")
	}
	switch {
	case a.RPID != "":
		a.rpID = a.RPID
	case o.RPID != "":
		a.rpID = o.RPID
	}
	clientData, err := a.clientData("webauthn.get", o.Challenge)
	if err != nil {
		return nil, err
	}
	a.Counter += a.Step
	authData := a.authData(0, a.Counter, nil)
	sum := sha256.Sum256(clientData)
	signed := sha256.Sum256(append(append([]byte(nil), authData...), sum[:]...))
	sig, err := ecdsa.SignASN1(rand.Reader, a.key, signed[:])
	if err != nil {
		return nil, err
	}
	out := map[string]any{
		"id":    b64.EncodeToString(a.credentialID),
		"rawId": b64.EncodeToString(a.credentialID),
		"type":  "public-key",
		"response": map[string]any{
			"clientDataJSON":    b64.EncodeToString(clientData),
			"authenticatorData": b64.EncodeToString(authData),
			"signature":         b64.EncodeToString(sig),
			"userHandle":        b64.EncodeToString(a.userHandle),
		},
		"clientExtensionResults": map[string]any{},
	}
	return json.Marshal(out)
}

func (a *Authenticator) clientData(typ, challenge string) ([]byte, error) {
	if challenge == "" {
		return nil, errors.New("passkeytest: options without a challenge")
	}
	return json.Marshal(map[string]any{"type": typ, "challenge": challenge, "origin": a.Origin, "crossOrigin": false})
}

func (a *Authenticator) authData(extra byte, counter uint32, attested []byte) []byte {
	rp := sha256.Sum256([]byte(a.rpID))
	flags := byte(flagUP) | extra
	if !a.NoUV {
		flags |= flagUV
	}
	if a.Synced {
		flags |= flagBE | flagBS
	}
	out := append([]byte(nil), rp[:]...)
	out = append(out, flags)
	out = binary.BigEndian.AppendUint32(out, counter)
	return append(out, attested...)
}

func pad32(b []byte) []byte {
	if len(b) >= 32 {
		return b
	}
	return append(make([]byte, 32-len(b)), b...)
}

// --- a minimal CBOR encoder (RFC 8949): what attestation objects need ---

func cborHead(major byte, n uint64) []byte {
	m := major << 5
	switch {
	case n < 24:
		return []byte{m | byte(n)}
	case n <= 0xff:
		return []byte{m | 24, byte(n)}
	case n <= 0xffff:
		return binary.BigEndian.AppendUint16([]byte{m | 25}, uint16(n))
	case n <= 0xffffffff:
		return binary.BigEndian.AppendUint32([]byte{m | 26}, uint32(n))
	default:
		return binary.BigEndian.AppendUint64([]byte{m | 27}, n)
	}
}

func cborInt(v int64) []byte {
	if v >= 0 {
		return cborHead(0, uint64(v))
	}
	return cborHead(1, uint64(-1-v))
}

func cborBytes(b []byte) []byte { return append(cborHead(2, uint64(len(b))), b...) }

func cborText(s string) []byte { return append(cborHead(3, uint64(len(s))), s...) }

// cborMap encodes alternating keys and values.
func cborMap(kv ...[]byte) []byte {
	out := cborHead(5, uint64(len(kv)/2))
	for _, p := range kv {
		out = append(out, p...)
	}
	return out
}
