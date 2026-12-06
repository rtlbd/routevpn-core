package nodes

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// AmneziaWG client parameters. The accepted set and every rule below follow
// what 3x-ui enforces for its native AmneziaWG inbound: v3.10.0, verified in
// the ADR-0006 gate, and v3.12.0, which the Agent now requires and which
// also bounds Jc, Jmin and Jmax (jcMax, jMax). The 3.1-only fields
// (headerProtectionKey, contentPaddingAddition, the timing ranges,
// randomTrailers, disableCookies) are not accepted: client support for them
// is not verified, so the Agent must leave them blank on the inbound.

// engineParamOrder is the canonical order of AmneziaWG client parameters in
// a configuration file.
var engineParamOrder = []string{
	"Jc", "Jmin", "Jmax", "S1", "S2", "S3", "S4", "H1", "H2", "H3", "H4", "I1", "I2", "I3", "I4", "I5",
}

// requiredEngineParams must always be present.
var requiredEngineParams = []string{"Jc", "Jmin", "Jmax", "S1", "S2"}

// Inbound maxima of the padding sizes (3x-ui: 1700 minus the message size).
var sMax = map[string]uint64{"S1": 1552, "S2": 1608, "S3": 1636, "S4": 32}

// 3x-ui v3.12.0 refuses more junk packets than AmneziaWG documents (Jc up
// to 128) and junk packets larger than one datagram (Jmin, Jmax up to
// 65535), on saving the inbound and on starting its device.
const (
	jcMax = 128
	jMax  = 65535
)

// maxSignatureLength bounds one I1..I5 value.
const maxSignatureLength = 1024

// signatureTags are the tags 3x-ui accepts in I1..I5.
var signatureTags = []string{"b", "t", "r", "rc", "rd", "d", "ds", "dz"}

func parseUint32(v string) (uint64, bool) {
	if v == "" || strings.TrimLeft(v, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.ParseUint(v, 10, 32)
	return n, err == nil
}

type hRange struct{ lo, hi uint64 }

func parseHeader(v string) (hRange, bool) {
	lo, hi, isRange := strings.Cut(v, "-")
	a, ok := parseUint32(lo)
	if !ok {
		return hRange{}, false
	}
	if !isRange {
		return hRange{a, a}, true
	}
	b, ok := parseUint32(hi)
	if !ok || a > b {
		return hRange{}, false
	}
	return hRange{a, b}, true
}

func (r hRange) String() string {
	if r.lo == r.hi {
		return strconv.FormatUint(r.lo, 10)
	}
	return strconv.FormatUint(r.lo, 10) + "-" + strconv.FormatUint(r.hi, 10)
}

// validSignature checks an I1..I5 chain of <tag args> elements. Arguments
// are printable ASCII without '<', '>' or '#' (a comment in a
// configuration file).
func validSignature(v string) error {
	if v == "" {
		return errors.New("must not be empty (omit it instead)")
	}
	if len(v) > maxSignatureLength {
		return fmt.Errorf("is longer than %d characters", maxSignatureLength)
	}
	for rest := v; rest != ""; {
		if rest[0] != '<' {
			return errors.New("must be a sequence of <tag ...> elements")
		}
		end := strings.IndexByte(rest, '>')
		if end < 0 {
			return errors.New("is missing an enclosing '>'")
		}
		body := rest[1:end]
		rest = rest[end+1:]
		tag, args, _ := strings.Cut(body, " ")
		if !slices.Contains(signatureTags, tag) {
			return fmt.Errorf("uses unknown tag <%s>", tag)
		}
		for _, c := range args {
			if c < 0x20 || c > 0x7e || c == '<' || c == '#' {
				return fmt.Errorf("has an invalid character in <%s>", tag)
			}
		}
	}
	return nil
}

// validateAmneziaWGParams checks a reported parameter map and returns it in
// canonical order with canonical values.
func validateAmneziaWGParams(in map[string]string) ([]EngineParam, error) {
	var unknown []string
	for k := range in {
		if !slices.Contains(engineParamOrder, k) {
			unknown = append(unknown, k)
		}
	}
	if len(unknown) > 0 {
		slices.Sort(unknown)
		return nil, fmt.Errorf("unsupported parameters %v", unknown)
	}
	for _, k := range requiredEngineParams {
		if _, ok := in[k]; !ok {
			return nil, fmt.Errorf("parameter %s is required", k)
		}
	}
	canon := map[string]string{}
	ints := map[string]uint64{}
	for _, k := range []string{"Jc", "Jmin", "Jmax", "S1", "S2", "S3", "S4"} {
		v, ok := in[k]
		if !ok {
			continue
		}
		n, ok := parseUint32(v)
		if !ok {
			return nil, fmt.Errorf("%s must be an integer between 0 and 4294967295", k)
		}
		if limit, isS := sMax[k]; isS && n > limit {
			return nil, fmt.Errorf("%s must be between 0 and %d", k, limit)
		}
		if k == "Jc" && n > jcMax {
			return nil, fmt.Errorf("%s must be between 0 and %d", k, jcMax)
		}
		if (k == "Jmin" || k == "Jmax") && n > jMax {
			return nil, fmt.Errorf("%s must be between 0 and %d", k, jMax)
		}
		ints[k] = n
		canon[k] = strconv.FormatUint(n, 10)
	}
	if ints["Jmin"] > ints["Jmax"] {
		return nil, errors.New("parameter Jmin must not exceed Jmax")
	}
	if ints["S1"]+56 == ints["S2"] {
		return nil, errors.New("S1+56 must not equal S2")
	}
	// H1..H4: a value or a low-high range; the four must not overlap, and
	// an absent Hn is the engine default n.
	var hs [4]hRange
	for i := range hs {
		k := "H" + strconv.Itoa(i+1)
		v, ok := in[k]
		if !ok {
			hs[i] = hRange{uint64(i + 1), uint64(i + 1)}
			continue
		}
		r, ok := parseHeader(v)
		if !ok {
			return nil, fmt.Errorf("%s must be an integer or a low-high range within 0..4294967295", k)
		}
		hs[i] = r
		canon[k] = r.String()
	}
	for i := range hs {
		for j := i + 1; j < len(hs); j++ {
			if hs[i].lo <= hs[j].hi && hs[j].lo <= hs[i].hi {
				return nil, fmt.Errorf("parameters H%d and H%d overlap", i+1, j+1)
			}
		}
	}
	for i := 1; i <= 5; i++ {
		k := "I" + strconv.Itoa(i)
		v, ok := in[k]
		if !ok {
			continue
		}
		if err := validSignature(v); err != nil {
			return nil, fmt.Errorf("%s %w", k, err)
		}
		canon[k] = v
	}
	out := make([]EngineParam, 0, len(canon))
	for _, k := range engineParamOrder {
		if v, ok := canon[k]; ok {
			out = append(out, EngineParam{Key: k, Value: v})
		}
	}
	return out, nil
}
