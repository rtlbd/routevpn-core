package cards

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"math/big"
	"strings"

	"github.com/google/uuid"
)

// Card numbers are exactly 12 digits with no separators, for example
// 431448376033: 11 digits from crypto/rand and a Damm check digit. The
// check digit catches every single-digit typo and every swap of adjacent
// digits before the database is queried.
//
// 11 random digits are about 36.5 bits, so a plain hash could be reversed
// by trying every number. Card numbers are therefore stored as an
// HMAC-SHA-256 under a key derived from a server secret (ADR-0031): a copy
// of the database alone does not reveal them. The hash column has a unique
// index, so a number can exist only once.
//
// So that a reseller who lost the export of a batch can download its unused
// cards again (ADR-0032), each number is also stored sealed: AES-256-GCM
// under a second key derived from the same secret, with the card's ID as
// additional data so a sealed number cannot be moved to another card. A
// number is opened only for a card that was never activated.

const (
	numberDataLen = 11
	// NumberLen is the length of a card number.
	NumberLen = numberDataLen + 1
)

// damm is the quasigroup table of the Damm algorithm (order 10, weakly
// totally anti-symmetric).
var damm = [10][10]byte{
	{0, 3, 1, 7, 5, 9, 8, 6, 4, 2},
	{7, 0, 9, 2, 1, 5, 4, 8, 6, 3},
	{4, 2, 0, 6, 8, 7, 1, 3, 5, 9},
	{1, 7, 5, 0, 9, 8, 3, 4, 2, 6},
	{6, 1, 2, 3, 0, 4, 5, 9, 7, 8},
	{3, 6, 7, 4, 2, 0, 9, 5, 8, 1},
	{5, 8, 6, 9, 7, 2, 0, 1, 3, 4},
	{8, 9, 4, 5, 3, 6, 2, 0, 1, 7},
	{9, 4, 3, 8, 6, 1, 7, 2, 0, 5},
	{2, 5, 8, 1, 4, 3, 6, 7, 9, 0},
}

// dammDigit returns the check digit for digits (ASCII '0'-'9').
func dammDigit(digits string) byte {
	var interim byte
	for i := 0; i < len(digits); i++ {
		interim = damm[interim][digits[i]-'0']
	}
	return '0' + interim
}

// newNumber returns a fresh card number.
func newNumber() (string, error) {
	limit := new(big.Int).Exp(big.NewInt(10), big.NewInt(numberDataLen), nil)
	n, err := rand.Int(rand.Reader, limit)
	if err != nil {
		return "", err
	}
	s := n.String()
	data := strings.Repeat("0", numberDataLen-len(s)) + s
	return data + string(dammDigit(data)), nil
}

// ParseNumber checks a card number: exactly 12 ASCII digits (surrounding
// white space is ignored, separators are not) with a valid check digit.
func ParseNumber(input string) (string, bool) {
	s := strings.TrimSpace(input)
	if len(s) != NumberLen {
		return "", false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return "", false
		}
	}
	if dammDigit(s[:numberDataLen]) != s[numberDataLen] {
		return "", false
	}
	return s, true
}

// hint is the last four digits, shown to staff and resellers to recognise
// a card (never enough to use it).
func hint(number string) string { return number[NumberLen-4:] }

// KeySize is the length of the card number key.
const KeySize = 32

// ErrKey reports an unusable card key.
var ErrKey = errors.New("cards: the card key must be 32 bytes")

// DeriveKey derives the card number key from a server secret with
// HKDF-SHA-256 under its own label, so the key is independent of every
// other use of the secret. The label is unchanged from ADR-0031, so cards
// made before the voucher system was removed keep working.
func DeriveKey(secret []byte) ([]byte, error) {
	if len(secret) < 32 {
		return nil, ErrKey
	}
	return hkdf.Key(sha256.New, secret, nil, "routevpn voucher card numbers v1", KeySize)
}

// numberHash is what is stored for a card number.
func numberHash(key []byte, number string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte(number))
	return m.Sum(nil)
}

// sealedLen is the length of a sealed number: nonce, number, tag.
const sealedLen = 12 + NumberLen + 16

// newSealer returns the AEAD that seals card numbers, under a key derived
// from the hash key with its own label.
func newSealer(key []byte) (cipher.AEAD, error) {
	k, err := hkdf.Key(sha256.New, key, nil, "routevpn card numbers sealed v1", KeySize)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(k)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

// sealNumber seals a card's number: nonce || ciphertext.
func sealNumber(aead cipher.AEAD, cardID uuid.UUID, number string) ([]byte, error) {
	nonce := make([]byte, aead.NonceSize(), sealedLen)
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	// The nonce is random (read above), not a fixed IV.
	return aead.Seal(nonce, nonce, []byte(number), cardID[:]), nil //nolint:gosec // G407: false positive
}

// ErrSealed reports a sealed number that cannot be opened (wrong key, or
// moved to another card).
var ErrSealed = errors.New("cards: a sealed card number could not be opened")

// openNumber opens a sealed number of the card.
func openNumber(aead cipher.AEAD, cardID uuid.UUID, sealed []byte) (string, error) {
	n := aead.NonceSize()
	if len(sealed) != sealedLen {
		return "", ErrSealed
	}
	p, err := aead.Open(nil, sealed[:n], sealed[n:], cardID[:])
	if err != nil {
		return "", ErrSealed
	}
	number, ok := ParseNumber(string(p))
	if !ok {
		return "", ErrSealed
	}
	return number, nil
}
