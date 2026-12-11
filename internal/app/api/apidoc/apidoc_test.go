package apidoc

import (
	"strings"
	"testing"
)

const tinySpec = `
openapi: 3.2.1
info: { title: t, version: "1" }
security: [ { bearerAuth: [] } ]
paths:
  /api/v1/devices:
    post:
      tags: [Devices]
      operationId: createDevice
      summary: Add a device
      requestBody:
        required: true
        content:
          application/json:
            schema:
              type: object
              additionalProperties: false
              required: [name]
              properties:
                name: { type: string, maxLength: 64 }
      responses:
        "201":
          description: The device.
          content:
            application/json:
              schema:
                type: object
                required: [data]
                properties:
                  data: { $ref: '#/components/schemas/Device' }
        "422": { description: Invalid input. }
components:
  schemas:
    Error:
      type: object
      required: [error]
      properties:
        error:
          type: object
          required: [code, message]
          properties:
            code: { type: string, examples: [validation_failed] }
            message: { type: string }
    Device:
      type: object
      additionalProperties: false
      required: [id, name, created_at, revoked_at]
      properties:
        id: { type: string, format: uuid }
        name: { type: string }
        created_at: { type: string, format: date-time }
        revoked_at: { type: [string, "null"], format: date-time }
`

func TestGenerateTinySpec(t *testing.T) {
	res, err := Generate([]byte(tinySpec), Options{Idempotent: map[string]bool{"POST /api/v1/devices": true}})
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	if len(res.Problems) > 0 {
		t.Fatalf("problems: %v", res.Problems)
	}
	page := string(res.Files["devices.md"])
	for _, want := range []string{
		"## Add a device",
		"`POST /api/v1/devices`",
		"| Idempotency-Key | Supported",
		`"name": "Pixel 9"`,
		`"revoked_at": null`,
		"`201 Created`",
	} {
		if !strings.Contains(page, want) {
			t.Errorf("devices.md lacks %q", want)
		}
	}
	if index := string(res.Files["README.md"]); !strings.Contains(index, "(OpenAPI 3.2.1)") {
		t.Error("README.md does not name the spec's OpenAPI version")
	}
}

func TestValidateReportsMismatches(t *testing.T) {
	sp, err := parseSpec([]byte(tinySpec))
	if err != nil {
		t.Fatalf("parseSpec: %v", err)
	}
	schema, _ := sp.deref(sp.lookup("#/components/schemas/Device"))
	bad := &object{}
	bad.set("id", "not-a-uuid")
	bad.set("name", "x")
	bad.set("created_at", "yesterday")
	bad.set("extra", true)
	got := strings.Join(sp.validate(bad, schema, "Device"), "\n")
	for _, want := range []string{"id", "created_at", "revoked_at", "extra"} {
		if !strings.Contains(got, want) {
			t.Errorf("validation did not report %q; got:\n%s", want, got)
		}
	}
}

func TestGenerateRefusesUnsupportedPathItemFields(t *testing.T) {
	for _, field := range []string{"query", "additionalOperations", "head"} {
		spec := strings.Replace(tinySpec, "    post:\n", "    "+field+": {}\n    post:\n", 1)
		if _, err := Generate([]byte(spec), Options{}); err == nil || !strings.Contains(err.Error(), field) {
			t.Errorf("Generate with path item field %q: err = %v, want an error naming it", field, err)
		}
	}
}
