package schema

import (
	"encoding/json"
	"strings"
	"testing"
)

func mustGenerateAndValidate(t *testing.T, raw string) string {
	t.Helper()
	out, err := GenerateJSON(json.RawMessage(raw), false)
	if err != nil {
		t.Fatalf("GenerateJSON(%s): %v", raw, err)
	}
	if errs := Validate(json.RawMessage(raw), out); len(errs) > 0 {
		t.Fatalf("generated %s failed validation for %s: %v", out, raw, errs)
	}
	return out
}

func TestGeneratePrimitivesAndHints(t *testing.T) {
	s := `{
		"type": "object",
		"required": ["city", "unit", "days"],
		"properties": {
			"city": {"type": "string"},
			"unit": {"type": "string", "enum": ["celsius", "fahrenheit"]},
			"days": {"type": "integer", "minimum": 2, "maximum": 7},
			"ratio": {"type": "number", "exclusiveMinimum": 1.0},
			"dry_run": {"type": "boolean"},
			"kind": {"const": "forecast"},
			"note": {"type": "string", "default": "brief"},
			"tag": {"type": "string", "examples": ["travel"]},
			"email": {"type": "string", "format": "email"},
			"site": {"type": "string", "format": "uri"},
			"when": {"type": "string", "format": "date"},
			"short": {"type": "string", "minLength": 12}
		}
	}`
	out := mustGenerateAndValidate(t, s)
	var doc map[string]any
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatal(err)
	}
	if doc["city"] != "Paris" || doc["unit"] != "celsius" || doc["days"] != float64(2) ||
		doc["kind"] != "forecast" || doc["note"] != "brief" || doc["tag"] != "travel" ||
		doc["email"] != "user@example.com" || doc["site"] != "https://example.com" ||
		doc["when"] != "2026-01-15" || doc["dry_run"] != true {
		t.Fatalf("unexpected generated doc: %v", doc)
	}
	if len(doc["short"].(string)) < 12 {
		t.Fatalf("minLength not met: %q", doc["short"])
	}
	if doc["ratio"].(float64) <= 1.0 {
		t.Fatalf("exclusiveMinimum not met: %v", doc["ratio"])
	}
}

func TestGenerateEmptyArraysRefsAndUnions(t *testing.T) {
	if out := mustGenerateAndValidate(t, ""); out != "{}" {
		t.Fatalf("empty schema: %s", out)
	}

	// Nested object, array minItems, $ref, allOf, anyOf, nullable type array.
	complexSchema := `{
		"$defs": {
			"Item": {
				"type": "object",
				"required": ["id"],
				"properties": {
					"id": {"type": "string"},
					"qty": {"type": "integer", "minimum": 1}
				}
			},
			"Node": {
				"type": "object",
				"properties": {
					"next": {"$ref": "#/$defs/Node"}
				}
			}
		},
		"allOf": [
			{"type": "object", "required": ["items"], "properties": {
				"items": {"type": "array", "minItems": 2, "items": {"$ref": "#/$defs/Item"}}
			}},
			{"type": "object", "properties": {
				"nickname": {"type": ["null", "string"]},
				"mode": {"anyOf": [{"type": "null"}, {"type": "string", "enum": ["fast", "safe"]}]},
				"loop": {"$ref": "#/$defs/Node"}
			}}
		]
	}`
	out := mustGenerateAndValidate(t, complexSchema)
	var doc map[string]any
	_ = json.Unmarshal([]byte(out), &doc)
	items := doc["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["id"] != "id_123" || doc["mode"] != "fast" {
		t.Fatalf("complex generated=%v", doc)
	}
}

func TestValidateCatchesErrors(t *testing.T) {
	s := json.RawMessage(`{
		"$defs": {"Coord": {"type": "object", "required": ["lat"], "properties": {"lat": {"type": "number", "minimum": -90, "maximum": 90}}}},
		"type": "object",
		"required": ["city", "count"],
		"additionalProperties": false,
		"properties": {
			"city": {"type": "string", "minLength": 2, "maxLength": 20, "pattern": "^[A-Za-z ]+$"},
			"count": {"type": "integer", "minimum": 1, "maximum": 10},
			"unit": {"type": "string", "enum": ["celsius", "fahrenheit"]},
			"kind": {"const": "weather"},
			"tags": {"type": "array", "minItems": 1, "maxItems": 2, "items": {"type": "string"}},
			"coord": {"$ref": "#/$defs/Coord"},
			"either": {"anyOf": [{"type": "string"}, {"type": "integer"}]}
		}
	}`)

	if errs := Validate(s, `{bad json`); len(errs) == 0 || !strings.Contains(errs[0], "invalid JSON") {
		t.Fatalf("bad json: %v", errs)
	}
	if errs := Validate(nil, `{"anything":1}`); len(errs) != 0 {
		t.Fatalf("empty schema should pass: %v", errs)
	}

	cases := map[string]string{
		`{}`:                                            "city: required field missing",
		`{"city":"A","count":1}`:                        "city: must be at least 2",
		`{"city":"123","count":1}`:                      "pattern",
		`{"city":"Paris","count":1.5}`:                  "count: must be integer",
		`{"city":"Paris","count":0}`:                    "count: must be >= 1",
		`{"city":"Paris","count":1,"unit":"kelvin"}`:    "unit: must be one of",
		`{"city":"Paris","count":1,"kind":"news"}`:      "kind: must equal weather",
		`{"city":"Paris","count":1,"tags":[]}`:          "tags: needs at least 1",
		`{"city":"Paris","count":1,"tags":[1]}`:         "tags[0]: must be string",
		`{"city":"Paris","count":1,"coord":{"lat":95}}`: "coord.lat: must be <= 90",
		`{"city":"Paris","count":1,"either":true}`:      "either: does not match any allowed schema",
		`{"city":"Paris","count":1,"extra":true}`:       "extra: unexpected field",
	}
	for input, want := range cases {
		errs := Validate(s, input)
		joined := strings.Join(errs, "; ")
		if !strings.Contains(joined, want) {
			t.Errorf("%s: got %v, want %q", input, errs, want)
		}
	}

	if errs := Validate(s, `{"city":"Paris","count":2,"unit":"celsius","kind":"weather","tags":["ok"],"coord":{"lat":48.8},"either":42}`); len(errs) != 0 {
		t.Fatalf("valid payload failed: %v", errs)
	}
}

func TestFieldsOrderAndBuildObject(t *testing.T) {
	s := json.RawMessage(`{
		"type": "object",
		"required": ["city", "empty_req"],
		"properties": {
			"unit": {"type": "string", "enum": ["c", "f"]},
			"city": {"type": "string", "description": "City name"},
			"empty_req": {"type": "string"},
			"days": {"type": "integer"},
			"ratio": {"type": "number"},
			"flag": {"type": "boolean"},
			"meta": {"type": "object"}
		}
	}`)
	fields := Fields(s)
	if len(fields) != 7 {
		t.Fatalf("fields=%+v", fields)
	}
	// Required fields come first alphabetically: city, empty_req; then optional: days, flag, meta, ratio, unit.
	gotOrder := make([]string, len(fields))
	for i, f := range fields {
		gotOrder[i] = f.Name
	}
	wantOrder := []string{"city", "empty_req", "days", "flag", "meta", "ratio", "unit"}
	if strings.Join(gotOrder, ",") != strings.Join(wantOrder, ",") {
		t.Fatalf("order=%v, want %v", gotOrder, wantOrder)
	}

	raw, err := BuildObject(fields, map[string]string{
		"city":      "Paris",
		"empty_req": "",
		"days":      "3",
		"ratio":     "0.5",
		"flag":      "true",
		"meta":      `{"a":1}`,
		"unit":      "",
	})
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	_ = json.Unmarshal([]byte(raw), &doc)
	if _, hasUnit := doc["unit"]; hasUnit {
		t.Fatalf("optional empty field should be omitted: %v", doc)
	}
	if doc["city"] != "Paris" || doc["empty_req"] != "" || doc["days"] != float64(3) ||
		doc["ratio"] != 0.5 || doc["flag"] != true || doc["meta"].(map[string]any)["a"] != float64(1) {
		t.Fatalf("built=%v", doc)
	}

	for field, bad := range map[string]string{
		"days": "abc", "ratio": "NaN", "flag": "maybe", "meta": "{bad",
	} {
		if _, err := BuildObject(fields, map[string]string{field: bad}); err == nil {
			t.Errorf("%s=%q should fail", field, bad)
		}
	}

	if FormatFieldValue("hi") != "hi" || FormatFieldValue(true) != "true" || FormatFieldValue(map[string]any{"a": 1}) != `{"a":1}` {
		t.Fatal("FormatFieldValue")
	}
}
