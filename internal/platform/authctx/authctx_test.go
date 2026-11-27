package authctx

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

func TestPrincipalPermissions(t *testing.T) {
	p := &Principal{UserID: uuid.New(), Permissions: []Permission{"users:read", "roles:read"}}
	if !p.Has("users:read") || p.Has("users:write") {
		t.Fatal("Has is wrong")
	}
	if !p.HasAll([]Permission{"users:read", "roles:read"}) || p.HasAll([]Permission{"users:read", "audit:read"}) {
		t.Fatal("HasAll is wrong")
	}
	if !p.HasAll(nil) {
		t.Fatal("empty set must be satisfied")
	}
	var nilP *Principal
	if nilP.Has("users:read") {
		t.Fatal("nil principal must have no permissions")
	}
}

func TestContextRoundTrip(t *testing.T) {
	if _, ok := From(context.Background()); ok {
		t.Fatal("empty context must have no principal")
	}
	p := &Principal{UserID: uuid.New()}
	got, ok := From(With(context.Background(), p))
	if !ok || got != p {
		t.Fatal("principal not round-tripped")
	}
	if _, ok := From(With(context.Background(), nil)); ok {
		t.Fatal("nil principal must not count as authenticated")
	}
}
