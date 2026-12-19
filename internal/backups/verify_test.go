package backups

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestCheckVerify(t *testing.T) {
	dest := uuid.New()
	key := identity // manage_db_test.go
	for _, c := range []struct {
		name string
		req  VerifyRequest
		want string // the invalid fields, comma-separated
	}{
		{"local", VerifyRequest{Source: SourceLocal, Dump: "routevpn-20261216T034500Z"}, ""},
		{"local with an identity", VerifyRequest{Source: SourceLocal, Dump: "routevpn-20261216T034500Z", AgeIdentity: " " + key + "\n"}, ""},
		{"destination", VerifyRequest{Source: SourceDestination, DestinationID: &dest, Dump: "routevpn-20261216T034500Z", AgeIdentity: key}, ""},
		{"destination without an identity", VerifyRequest{Source: SourceDestination, DestinationID: &dest, Dump: "routevpn-20261216T034500Z"}, "age_identity"},
		{"destination without an id", VerifyRequest{Source: SourceDestination, Dump: "routevpn-20261216T034500Z", AgeIdentity: key}, "destination_id"},
		{"local with a destination", VerifyRequest{Source: SourceLocal, DestinationID: &dest, Dump: "routevpn-20261216T034500Z"}, "destination_id"},
		{"bad dump and source", VerifyRequest{Source: "s3", Dump: "../etc/passwd"}, "dump,source"},
		{"bad identity", VerifyRequest{Source: SourceLocal, Dump: "routevpn-20261216T034500Z", AgeIdentity: "AGE-SECRET-KEY-1; rm"}, "age_identity"},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := c.req
			p, err := checkVerify(&req)
			if got := strings.Join(fieldsOf(err), ","); got != c.want {
				t.Fatalf("fields %q, want %q (%v)", got, c.want, err)
			}
			if c.want != "" {
				return
			}
			if p.Dump != req.Dump || p.Source != req.Source || (req.DestinationID == nil) != (p.DestinationID == nil) {
				t.Fatalf("params %+v", p)
			}
			if req.AgeIdentity != "" && req.AgeIdentity != key {
				t.Fatalf("identity not trimmed: %q", req.AgeIdentity)
			}
		})
	}
}
