package vouchers

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"math/big"
	"strings"
)

// Codes are 128 random bits written in Crockford's base32 (26 symbols)
// followed by Crockford's mod-37 check symbol, grouped for reading:
// XXXXX-XXXXX-XXXXX-XXXXX-XXXXX-XX. Input is case-insensitive, ignores
// hyphens and spaces, and reads I and L as 1 and O as 0.

const (
	alphabet      = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	checkAlphabet = alphabet + "*~$=U"
	dataLen       = 26
	codeLen       = dataLen + 1
)

// errMalformed reports input that cannot be a voucher code.
var errMalformed = errors.New("vouchers: malformed code")

func checkSymbol(v *big.Int) byte {
	m := new(big.Int).Mod(v, big.NewInt(37))
	return checkAlphabet[m.Int64()]
}

// newCode returns a fresh code (normalised, without hyphens).
func newCode() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	v := new(big.Int).SetBytes(b)
	out := make([]byte, codeLen)
	t := new(big.Int).Set(v)
	base := big.NewInt(32)
	mod := new(big.Int)
	for i := dataLen - 1; i >= 0; i-- {
		t.DivMod(t, base, mod)
		out[i] = alphabet[mod.Int64()]
	}
	out[dataLen] = checkSymbol(v)
	return string(out), nil
}

// Display groups a normalised code for people.
func Display(code string) string {
	var b strings.Builder
	for i := 0; i < len(code); i += 5 {
		if i > 0 {
			b.WriteByte('-')
		}
		end := min(i+5, len(code))
		b.WriteString(code[i:end])
	}
	return b.String()
}

// normalise parses user input into the canonical code and checks its check
// symbol.
func normalise(input string) (string, error) {
	if len(input) > 64 {
		return "", errMalformed
	}
	var b strings.Builder
	for _, r := range strings.ToUpper(input) {
		switch r {
		case '-', ' ':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		b.WriteRune(r)
	}
	code := b.String()
	if len(code) != codeLen {
		return "", errMalformed
	}
	v := new(big.Int)
	for i := 0; i < dataLen; i++ {
		k := strings.IndexByte(alphabet, code[i])
		if k < 0 {
			return "", errMalformed
		}
		v.Lsh(v, 5)
		v.Or(v, big.NewInt(int64(k)))
	}
	if v.BitLen() > 128 || code[dataLen] != checkSymbol(v) {
		return "", errMalformed
	}
	return code, nil
}

// hash is what is stored for a normalised code.
func hash(code string) []byte {
	h := sha256.Sum256([]byte(code))
	return h[:]
}

// hint is the last four data symbols (shown to support, never enough to redeem).
func hint(code string) string { return code[dataLen-4 : dataLen] }
