// Package schema generates example JSON payloads, extracts form fields, and
// validates JSON values against JSON Schema definitions used by OpenAI tools
// and structured outputs.
package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Field describes one top-level property of an object JSON Schema.
type Field struct {
	Name        string
	Type        string
	Description string
	Required    bool
	Nullable    bool
	Enum        []any
	Default     any
	Example     any
	Schema      json.RawMessage
}

func decodeSchema(raw json.RawMessage) (map[string]any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	m, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("schema must be a JSON object")
	}
	return m, nil
}

// resolveRef resolves local JSON pointers such as #/$defs/Foo or #/definitions/Foo.
func resolveRef(root, s map[string]any, depth int) (map[string]any, int) {
	for depth <= 16 {
		ref, _ := s["$ref"].(string)
		if !strings.HasPrefix(ref, "#/") {
			return s, depth
		}
		target := lookupPointer(root, ref[2:])
		if target == nil {
			return s, depth
		}
		// Merge sibling keys (JSON Schema 2020-12) over the target without
		// dropping target properties.
		if len(s) > 1 {
			merged := make(map[string]any, len(target)+len(s))
			for k, v := range target {
				merged[k] = v
			}
			for k, v := range s {
				if k != "$ref" {
					merged[k] = v
				}
			}
			s = merged
		} else {
			s = target
		}
		depth++
	}
	return s, depth
}

func lookupPointer(root map[string]any, pointer string) map[string]any {
	var cur any = root
	for _, seg := range strings.Split(pointer, "/") {
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur, ok = m[seg]
		if !ok {
			return nil
		}
	}
	m, _ := cur.(map[string]any)
	return m
}

func mergeAllOf(root, s map[string]any, depth int) map[string]any {
	raw, ok := s["allOf"].([]any)
	if !ok || len(raw) == 0 {
		return s
	}
	out := make(map[string]any, len(s))
	for k, v := range s {
		if k != "allOf" {
			out[k] = v
		}
	}
	props := map[string]any{}
	if existing, ok := out["properties"].(map[string]any); ok {
		for k, v := range existing {
			props[k] = v
		}
	}
	reqSet := map[string]bool{}
	for _, r := range stringSlice(out["required"]) {
		reqSet[r] = true
	}
	for _, entry := range raw {
		sub, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		sub, _ = resolveRef(root, sub, depth)
		sub = mergeAllOf(root, sub, depth+1)
		if t, ok := sub["type"]; ok && out["type"] == nil {
			out["type"] = t
		}
		if subProps, ok := sub["properties"].(map[string]any); ok {
			for k, v := range subProps {
				props[k] = v
			}
		}
		for _, r := range stringSlice(sub["required"]) {
			reqSet[r] = true
		}
	}
	if len(props) > 0 {
		out["properties"] = props
	}
	if len(reqSet) > 0 {
		reqs := make([]any, 0, len(reqSet))
		for r := range reqSet {
			reqs = append(reqs, r)
		}
		out["required"] = reqs
	}
	return out
}

func pickUnionBranch(root, s map[string]any, key string, depth int) map[string]any {
	raw, ok := s[key].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	var first map[string]any
	for _, entry := range raw {
		sub, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		sub, _ = resolveRef(root, sub, depth)
		if first == nil {
			first = sub
		}
		if primaryType(sub) != "null" {
			return sub
		}
	}
	return first
}

func primaryType(s map[string]any) string {
	switch t := s["type"].(type) {
	case string:
		return t
	case []any:
		for _, entry := range t {
			if str, ok := entry.(string); ok && str != "null" {
				return str
			}
		}
		if len(t) > 0 {
			if str, ok := t[0].(string); ok {
				return str
			}
		}
	}
	if _, ok := s["properties"]; ok {
		return "object"
	}
	if _, ok := s["items"]; ok {
		return "array"
	}
	return ""
}

// Generate builds an example Go value matching schemaRaw.
func Generate(schemaRaw json.RawMessage) (any, error) {
	root, err := decodeSchema(schemaRaw)
	if err != nil {
		return nil, err
	}
	if root == nil {
		return map[string]any{}, nil
	}
	return generateValue(root, root, "", 0), nil
}

// GenerateJSON builds an example JSON string matching schemaRaw.
func GenerateJSON(schemaRaw json.RawMessage, indent bool) (string, error) {
	val, err := Generate(schemaRaw)
	if err != nil {
		return "", err
	}
	var b []byte
	if indent {
		b, err = json.MarshalIndent(val, "", "  ")
	} else {
		b, err = json.Marshal(val)
	}
	if err != nil {
		return "", err
	}
	return string(b), nil
}

func generateValue(root, s map[string]any, propName string, depth int) any {
	if depth > 16 || s == nil {
		return nil
	}
	s, depth = resolveRef(root, s, depth)
	if depth > 16 {
		return nil
	}
	s = mergeAllOf(root, s, depth)

	if v, ok := s["const"]; ok {
		return v
	}
	if v, ok := s["default"]; ok {
		return v
	}
	if ex, ok := s["examples"].([]any); ok && len(ex) > 0 {
		return ex[0]
	}
	if ex, ok := s["example"]; ok {
		return ex
	}
	if en, ok := s["enum"].([]any); ok && len(en) > 0 {
		return en[0]
	}

	for _, key := range []string{"anyOf", "oneOf"} {
		if branch := pickUnionBranch(root, s, key, depth+1); branch != nil {
			return generateValue(root, branch, propName, depth+1)
		}
	}

	switch primaryType(s) {
	case "object":
		props, _ := s["properties"].(map[string]any)
		out := make(map[string]any, len(props))
		keys := make([]string, 0, len(props))
		for k := range props {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			sub, _ := props[k].(map[string]any)
			out[k] = generateValue(root, sub, k, depth+1)
		}
		return out
	case "array":
		n := 1
		if minItems, ok := asInt(s["minItems"]); ok && minItems > n {
			n = minItems
		}
		if maxItems, ok := asInt(s["maxItems"]); ok && maxItems < n {
			n = maxItems
		}
		itemsSchema, _ := s["items"].(map[string]any)
		out := make([]any, 0, n)
		for i := 0; i < n; i++ {
			if itemsSchema == nil {
				out = append(out, "example")
			} else {
				out = append(out, generateValue(root, itemsSchema, propName, depth+1))
			}
		}
		return out
	case "integer":
		return generateInteger(s, propName)
	case "number":
		return generateNumber(s)
	case "boolean":
		return true
	case "null":
		return nil
	case "string":
		return generateString(s, propName)
	default:
		return map[string]any{}
	}
}

func generateString(s map[string]any, propName string) string {
	val := "example"
	format, _ := s["format"].(string)
	switch strings.ToLower(format) {
	case "email", "idn-email":
		val = "user@example.com"
	case "uri", "url", "iri", "uri-reference":
		val = "https://example.com"
	case "date":
		val = "2026-01-15"
	case "time":
		val = "12:00:00Z"
	case "date-time":
		val = "2026-01-15T12:00:00Z"
	case "duration":
		val = "PT5M"
	case "uuid":
		val = "00000000-0000-4000-8000-000000000001"
	case "ipv4":
		val = "192.0.2.1"
	case "ipv6":
		val = "2001:db8::1"
	case "hostname", "idn-hostname":
		val = "example.com"
	case "regex":
		val = "^[a-z0-9_-]+$"
	case "json-pointer":
		val = "/items/0"
	default:
		desc, _ := s["description"].(string)
		if detected := detectStringExample(propName, desc); detected != "" {
			val = detected
		}
	}
	if minLen, ok := asInt(s["minLength"]); ok && utf8.RuneCountInString(val) < minLen {
		val += strings.Repeat("x", minLen-utf8.RuneCountInString(val))
	}
	if maxLen, ok := asInt(s["maxLength"]); ok && maxLen >= 0 && utf8.RuneCountInString(val) > maxLen {
		r := []rune(val)
		val = string(r[:maxLen])
	}
	return val
}

func tokenizeName(name string) []string {
	if name == "" {
		return nil
	}
	var tokens []string
	var cur []rune
	runes := []rune(name)
	flush := func() {
		if len(cur) > 0 {
			tokens = append(tokens, strings.ToLower(string(cur)))
			cur = cur[:0]
		}
	}
	for i, r := range runes {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			continue
		}
		if len(cur) > 0 && unicode.IsUpper(r) {
			prev := runes[i-1]
			hasNextLower := i+1 < len(runes) && unicode.IsLower(runes[i+1])
			if unicode.IsLower(prev) || unicode.IsDigit(prev) || (unicode.IsUpper(prev) && hasNextLower) {
				flush()
			}
		}
		cur = append(cur, r)
	}
	flush()
	return tokens
}

func hasAnyToken(tokens []string, candidates ...string) bool {
	for _, t := range tokens {
		for _, c := range candidates {
			if t == c {
				return true
			}
		}
	}
	return false
}

func detectStringExample(propName, description string) string {
	tokens := tokenizeName(propName)
	norm := strings.Join(tokens, "_")

	switch {
	case hasAnyToken(tokens, "glob") || norm == "file_pattern" || norm == "path_pattern":
		return "**/*.go"
	case hasAnyToken(tokens, "dir", "directory", "folder", "cwd", "workdir", "workspace") || norm == "working_dir" || norm == "root_dir":
		return "./workspace"
	case norm == "filename" || norm == "file_name" || norm == "basename":
		return "example.txt"
	case hasAnyToken(tokens, "path", "file", "filepath") || norm == "file_path" || norm == "source_path" || norm == "dest_path" || norm == "target_path" || norm == "input_path" || norm == "output_path":
		return "src/example.txt"
	case hasAnyToken(tokens, "command", "cmd", "bash", "exec", "cmdline") || norm == "shell_command" || norm == "command_line" || norm == "script":
		return "echo hello"
	case norm == "args" || norm == "arguments" || norm == "flags":
		return "--verbose"
	case hasAnyToken(tokens, "url", "uri", "href", "endpoint", "webhook", "callback") || norm == "link" || norm == "base_url":
		return "https://example.com"
	case hasAnyToken(tokens, "email", "mail") || norm == "recipient" || norm == "sender":
		return "user@example.com"
	case hasAnyToken(tokens, "hostname", "domain") || norm == "host" || norm == "server":
		return "example.com"
	case hasAnyToken(tokens, "ip", "ipv4") || norm == "ip_address":
		return "192.0.2.1"
	case norm == "method" || norm == "http_method":
		return "GET"
	case hasAnyToken(tokens, "regex", "regexp", "pattern"):
		return "TODO|FIXME"
	case hasAnyToken(tokens, "sql") || norm == "sql_query":
		return "SELECT id, name FROM items LIMIT 10"
	case hasAnyToken(tokens, "query", "search", "keyword") || norm == "q" || norm == "filter":
		return "example query"
	case hasAnyToken(tokens, "json", "payload") || norm == "json_body":
		return "{}"
	case norm == "diff" || norm == "patch":
		return "--- a/file.txt\n+++ b/file.txt\n@@ -1 +1 @@\n-old\n+new"
	case norm == "code" || norm == "source_code" || norm == "snippet" || norm == "code_snippet":
		return "print('hello')"
	case hasAnyToken(tokens, "language", "lang") || norm == "programming_language":
		return "python"
	case norm == "locale":
		return "en-US"
	case norm == "currency":
		return "USD"
	case norm == "country":
		return "US"
	case norm == "timezone" || norm == "tz":
		return "UTC"
	case norm == "branch" || norm == "ref":
		return "main"
	case hasAnyToken(tokens, "repo", "repository"):
		return "org/repo"
	case hasAnyToken(tokens, "commit", "sha", "hash"):
		return "a1b2c3d"
	case norm == "env" || norm == "environment":
		return "staging"
	case norm == "version" || norm == "semver":
		return "1.0.0"
	case hasAnyToken(tokens, "uuid", "guid"):
		return "00000000-0000-4000-8000-000000000001"
	case hasAnyToken(tokens, "token", "secret", "password") || norm == "api_key":
		return "tok_example_123"
	case norm == "id" || (len(tokens) > 0 && tokens[len(tokens)-1] == "id"):
		return "id_123"
	case hasAnyToken(tokens, "username", "login", "handle"):
		return "alice"
	case norm == "first_name":
		return "Alice"
	case norm == "last_name":
		return "Smith"
	case norm == "name" || norm == "author" || norm == "owner":
		return "Alice"
	case hasAnyToken(tokens, "phone", "tel"):
		return "+1-555-0100"
	case hasAnyToken(tokens, "datetime", "timestamp") || norm == "created_at" || norm == "updated_at":
		return "2026-01-15T12:00:00Z"
	case hasAnyToken(tokens, "date"):
		return "2026-01-15"
	case norm == "time":
		return "12:00:00"
	case hasAnyToken(tokens, "color", "colour"):
		return "#2dd4bf"
	case hasAnyToken(tokens, "mime") || norm == "content_type":
		return "application/json"
	case hasAnyToken(tokens, "encoding", "charset"):
		return "utf-8"
	case hasAnyToken(tokens, "title", "subject", "headline"):
		return "Example title"
	case hasAnyToken(tokens, "summary", "description", "desc"):
		return "Example description"
	case hasAnyToken(tokens, "message", "msg", "prompt", "text", "body", "content", "note", "comment", "reason"):
		return "Example message"
	case hasAnyToken(tokens, "city", "location"):
		return "Paris"
	case norm == "unit":
		return "celsius"
	}

	d := strings.ToLower(description)
	if d == "" {
		return ""
	}
	switch {
	case strings.Contains(d, "directory") || strings.Contains(d, "folder") || strings.Contains(d, "working dir"):
		return "./workspace"
	case strings.Contains(d, "file path") || strings.Contains(d, "filepath") || strings.Contains(d, "path to") || strings.Contains(d, "filename") || strings.Contains(d, "file name"):
		return "src/example.txt"
	case strings.Contains(d, "shell command") || strings.Contains(d, "command to run") || strings.Contains(d, "command to execute") || strings.Contains(d, "bash command") || strings.Contains(d, "terminal command"):
		return "echo hello"
	case strings.Contains(d, "url") || strings.Contains(d, "uri") || strings.Contains(d, "endpoint") || strings.Contains(d, "http"):
		return "https://example.com"
	case strings.Contains(d, "email"):
		return "user@example.com"
	case strings.Contains(d, "regex") || strings.Contains(d, "regular expression"):
		return "TODO|FIXME"
	case strings.Contains(d, "sql"):
		return "SELECT id, name FROM items LIMIT 10"
	case strings.Contains(d, "json"):
		return "{}"
	case strings.Contains(d, "uuid"):
		return "00000000-0000-4000-8000-000000000001"
	case strings.Contains(d, "city"):
		return "Paris"
	case strings.Contains(d, "date"):
		return "2026-01-15"
	case strings.Contains(d, "branch"):
		return "main"
	case strings.Contains(d, "ip address") || strings.Contains(d, "ipv4"):
		return "192.0.2.1"
	case strings.Contains(d, "hostname") || strings.Contains(d, "domain"):
		return "example.com"
	}
	return ""
}

func generateInteger(s map[string]any, propName string) int64 {
	val := int64(1)
	tokens := tokenizeName(propName)
	norm := strings.Join(tokens, "_")
	switch {
	case hasAnyToken(tokens, "port"):
		val = 8080
	case hasAnyToken(tokens, "limit", "count") || norm == "max_results" || norm == "page_size" || norm == "per_page" || norm == "top_k":
		val = 10
	case hasAnyToken(tokens, "offset", "skip"):
		val = 0
	case norm == "end_line":
		val = 20
	case norm == "timeout_ms" || norm == "delay_ms" || norm == "interval_ms" || norm == "duration_ms":
		val = 1000
	case hasAnyToken(tokens, "timeout") || norm == "timeout_s" || norm == "timeout_sec" || norm == "timeout_seconds":
		val = 30
	case norm == "status" || norm == "status_code" || norm == "http_status":
		val = 200
	case norm == "year":
		val = 2026
	case norm == "age":
		val = 30
	}
	if minV, ok := asFloat(s["minimum"]); ok {
		ceil := int64(math.Ceil(minV))
		if val < ceil {
			val = ceil
		}
	}
	if exMin, ok := asFloat(s["exclusiveMinimum"]); ok {
		need := int64(math.Floor(exMin)) + 1
		if val < need {
			val = need
		}
	}
	if maxV, ok := asFloat(s["maximum"]); ok {
		floor := int64(math.Floor(maxV))
		if val > floor {
			val = floor
		}
	}
	if exMax, ok := asFloat(s["exclusiveMaximum"]); ok {
		limit := int64(math.Ceil(exMax)) - 1
		if val > limit {
			val = limit
		}
	}
	return val
}

func generateNumber(s map[string]any) float64 {
	val := 1.0
	if minV, ok := asFloat(s["minimum"]); ok && val < minV {
		val = minV
	}
	if exMin, ok := asFloat(s["exclusiveMinimum"]); ok && val <= exMin {
		val = exMin + 0.5
	}
	if maxV, ok := asFloat(s["maximum"]); ok && val > maxV {
		val = maxV
	}
	if exMax, ok := asFloat(s["exclusiveMaximum"]); ok && val >= exMax {
		val = exMax - 0.5
	}
	return val
}

// Validate checks valueRaw (a JSON document string) against schemaRaw and
// returns concise validation errors, or nil when valid.
func Validate(schemaRaw json.RawMessage, valueRaw string) []string {
	dec := json.NewDecoder(strings.NewReader(strings.TrimSpace(valueRaw)))
	dec.UseNumber()
	var val any
	if err := dec.Decode(&val); err != nil {
		return []string{fmt.Sprintf("invalid JSON: %v", err)}
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return []string{"invalid JSON: trailing data"}
	}

	root, err := decodeSchema(schemaRaw)
	if err != nil {
		return []string{fmt.Sprintf("invalid schema: %v", err)}
	}
	if len(root) == 0 {
		return nil
	}
	return validateValue(root, root, val, "", 0)
}

func validateValue(root, s map[string]any, val any, path string, depth int) []string {
	if depth > 16 || len(s) == 0 {
		return nil
	}
	s, depth = resolveRef(root, s, depth)
	if depth > 16 || len(s) == 0 {
		return nil
	}

	label := path
	if label == "" {
		label = "value"
	}

	var errs []string
	if rawAll, ok := s["allOf"].([]any); ok {
		for _, entry := range rawAll {
			if sub, ok := entry.(map[string]any); ok {
				errs = append(errs, validateValue(root, sub, val, path, depth+1)...)
			}
		}
	}
	if rawAny, ok := s["anyOf"].([]any); ok && len(rawAny) > 0 {
		matched := false
		for _, entry := range rawAny {
			if sub, ok := entry.(map[string]any); ok {
				if len(validateValue(root, sub, val, path, depth+1)) == 0 {
					matched = true
					break
				}
			}
		}
		if !matched {
			errs = append(errs, fmt.Sprintf("%s: does not match any allowed schema", label))
		}
	}
	if rawOne, ok := s["oneOf"].([]any); ok && len(rawOne) > 0 {
		matches := 0
		for _, entry := range rawOne {
			if sub, ok := entry.(map[string]any); ok {
				if len(validateValue(root, sub, val, path, depth+1)) == 0 {
					matches++
				}
			}
		}
		if matches != 1 {
			errs = append(errs, fmt.Sprintf("%s: must match exactly one schema (matched %d)", label, matches))
		}
	}

	if wantConst, ok := s["const"]; ok {
		if !jsonEqual(val, wantConst) {
			errs = append(errs, fmt.Sprintf("%s: must equal %v", label, wantConst))
		}
	}
	if rawEnum, ok := s["enum"].([]any); ok && len(rawEnum) > 0 {
		matched := false
		for _, opt := range rawEnum {
			if jsonEqual(val, opt) {
				matched = true
				break
			}
		}
		if !matched {
			errs = append(errs, fmt.Sprintf("%s: must be one of %v", label, rawEnum))
		}
	}

	if allowed := allowedTypes(s["type"]); len(allowed) > 0 {
		if !matchesAnyType(val, allowed) {
			errs = append(errs, fmt.Sprintf("%s: must be %s", label, strings.Join(allowed, " or ")))
			return errs
		}
	}

	switch v := val.(type) {
	case map[string]any:
		errs = append(errs, validateObject(root, s, v, path, depth)...)
	case []any:
		errs = append(errs, validateArray(root, s, v, path, depth)...)
	case string:
		errs = append(errs, validateString(s, v, label)...)
	case json.Number:
		errs = append(errs, validateNumber(s, v, label)...)
	case float64:
		errs = append(errs, validateNumber(s, json.Number(strconv.FormatFloat(v, 'f', -1, 64)), label)...)
	}
	return errs
}

func validateObject(root, s map[string]any, obj map[string]any, path string, depth int) []string {
	var errs []string
	props, _ := s["properties"].(map[string]any)
	for _, req := range stringSlice(s["required"]) {
		if _, ok := obj[req]; !ok {
			errs = append(errs, fmt.Sprintf("%s: required field missing", joinPath(path, req)))
		}
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		p := joinPath(path, k)
		if sub, ok := props[k].(map[string]any); ok {
			errs = append(errs, validateValue(root, sub, obj[k], p, depth+1)...)
			continue
		}
		switch add := s["additionalProperties"].(type) {
		case bool:
			if !add {
				errs = append(errs, fmt.Sprintf("%s: unexpected field", p))
			}
		case map[string]any:
			errs = append(errs, validateValue(root, add, obj[k], p, depth+1)...)
		}
	}
	return errs
}

func validateArray(root, s map[string]any, arr []any, path string, depth int) []string {
	label := path
	if label == "" {
		label = "value"
	}
	var errs []string
	if minItems, ok := asInt(s["minItems"]); ok && len(arr) < minItems {
		errs = append(errs, fmt.Sprintf("%s: needs at least %d item(s)", label, minItems))
	}
	if maxItems, ok := asInt(s["maxItems"]); ok && len(arr) > maxItems {
		errs = append(errs, fmt.Sprintf("%s: allows at most %d item(s)", label, maxItems))
	}
	if items, ok := s["items"].(map[string]any); ok {
		for i, elem := range arr {
			errs = append(errs, validateValue(root, items, elem, fmt.Sprintf("%s[%d]", label, i), depth+1)...)
		}
	}
	return errs
}

func validateString(s map[string]any, str, label string) []string {
	var errs []string
	n := utf8.RuneCountInString(str)
	if minLen, ok := asInt(s["minLength"]); ok && n < minLen {
		errs = append(errs, fmt.Sprintf("%s: must be at least %d character(s)", label, minLen))
	}
	if maxLen, ok := asInt(s["maxLength"]); ok && n > maxLen {
		errs = append(errs, fmt.Sprintf("%s: must be at most %d character(s)", label, maxLen))
	}
	if pat, ok := s["pattern"].(string); ok && pat != "" {
		re, err := regexp.Compile(pat)
		if err == nil && !re.MatchString(str) {
			errs = append(errs, fmt.Sprintf("%s: does not match pattern %q", label, pat))
		}
	}
	return errs
}

func validateNumber(s map[string]any, num json.Number, label string) []string {
	f, err := num.Float64()
	if err != nil {
		return []string{fmt.Sprintf("%s: invalid number", label)}
	}
	var errs []string
	if minV, ok := asFloat(s["minimum"]); ok && f < minV {
		errs = append(errs, fmt.Sprintf("%s: must be >= %v", label, minV))
	}
	if exMin, ok := asFloat(s["exclusiveMinimum"]); ok && f <= exMin {
		errs = append(errs, fmt.Sprintf("%s: must be > %v", label, exMin))
	}
	if maxV, ok := asFloat(s["maximum"]); ok && f > maxV {
		errs = append(errs, fmt.Sprintf("%s: must be <= %v", label, maxV))
	}
	if exMax, ok := asFloat(s["exclusiveMaximum"]); ok && f >= exMax {
		errs = append(errs, fmt.Sprintf("%s: must be < %v", label, exMax))
	}
	return errs
}

func allowedTypes(raw any) []string {
	switch t := raw.(type) {
	case string:
		return []string{t}
	case []any:
		return stringSlice(t)
	}
	return nil
}

func matchesAnyType(val any, allowed []string) bool {
	for _, t := range allowed {
		switch t {
		case "null":
			if val == nil {
				return true
			}
		case "boolean":
			if _, ok := val.(bool); ok {
				return true
			}
		case "string":
			if _, ok := val.(string); ok {
				return true
			}
		case "object":
			if _, ok := val.(map[string]any); ok {
				return true
			}
		case "array":
			if _, ok := val.([]any); ok {
				return true
			}
		case "number":
			if _, ok := val.(json.Number); ok {
				return true
			}
			if _, ok := val.(float64); ok {
				return true
			}
		case "integer":
			if n, ok := val.(json.Number); ok {
				if _, err := n.Int64(); err == nil {
					return true
				}
				if f, err := n.Float64(); err == nil && math.Trunc(f) == f {
					return true
				}
			}
			if f, ok := val.(float64); ok && math.Trunc(f) == f {
				return true
			}
		}
	}
	return false
}

func jsonEqual(a, b any) bool {
	if na, ok := toFloat(a); ok {
		if nb, ok := toFloat(b); ok {
			return na == nb
		}
		return false
	}
	ba, _ := json.Marshal(a)
	bb, _ := json.Marshal(b)
	return bytes.Equal(ba, bb)
}

func toFloat(v any) (float64, bool) {
	switch x := v.(type) {
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case float64:
		return x, true
	case int64:
		return float64(x), true
	case int:
		return float64(x), true
	}
	return 0, false
}

func asFloat(v any) (float64, bool) {
	return toFloat(v)
}

func asInt(v any) (int, bool) {
	switch x := v.(type) {
	case json.Number:
		i, err := x.Int64()
		return int(i), err == nil
	case float64:
		return int(x), true
	case int:
		return x, true
	}
	return 0, false
}

func stringSlice(v any) []string {
	raw, ok := v.([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, entry := range raw {
		if s, ok := entry.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

func joinPath(prefix, key string) string {
	if prefix == "" {
		return key
	}
	return prefix + "." + key
}

// Fields extracts top-level object properties from schemaRaw, sorted with
// required fields first and then alphabetically by name.
func Fields(schemaRaw json.RawMessage) []Field {
	root, err := decodeSchema(schemaRaw)
	if err != nil || len(root) == 0 {
		return nil
	}
	s, _ := resolveRef(root, root, 0)
	s = mergeAllOf(root, s, 0)
	props, ok := s["properties"].(map[string]any)
	if !ok || len(props) == 0 {
		return nil
	}
	reqSet := map[string]bool{}
	for _, r := range stringSlice(s["required"]) {
		reqSet[r] = true
	}

	out := make([]Field, 0, len(props))
	for name, rawProp := range props {
		prop, ok := rawProp.(map[string]any)
		if !ok {
			continue
		}
		prop, _ = resolveRef(root, prop, 0)
		prop = mergeAllOf(root, prop, 0)
		f := Field{
			Name:     name,
			Type:     primaryType(prop),
			Required: reqSet[name],
			Nullable: isNullableSchema(root, prop, 0),
			Default:  prop["default"],
		}
		f.Description, _ = prop["description"].(string)
		if en, ok := prop["enum"].([]any); ok {
			f.Enum = en
		}
		if ex, ok := prop["examples"].([]any); ok && len(ex) > 0 {
			f.Example = ex[0]
		} else if ex, ok := prop["example"]; ok {
			f.Example = ex
		}
		f.Schema, _ = json.Marshal(prop)
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Required != out[j].Required {
			return out[i].Required
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// FormatFieldValue formats a generated or default field value as text for a
// single-line form input.
func FormatFieldValue(v any) string {
	if v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case json.Number:
		return x.String()
	case int:
		return strconv.Itoa(x)
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	default:
		b, err := json.Marshal(x)
		if err != nil {
			return ""
		}
		return string(b)
	}
}

// BuildObject converts form input values according to fields and encodes a
// compact JSON object string.
func BuildObject(fields []Field, values map[string]string) (string, error) {
	obj := make(map[string]any, len(fields))
	for _, f := range fields {
		raw, present := values[f.Name]
		if !present {
			continue
		}
		if isEmptyFieldInput(f, raw) {
			if f.Required && (f.Type == "string" || f.Type == "") {
				obj[f.Name] = ""
			}
			continue
		}
		parsed, err := parseFieldInput(f, raw)
		if err != nil {
			return "", err
		}
		obj[f.Name] = parsed
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// BuildEditorObject formats all schema fields as a pretty-printed JSON object
// for external editors and raw JSON editing. Required empty fields get typed
// empty values, and optional empty fields are included as null.
func BuildEditorObject(fields []Field, values map[string]string) (string, error) {
	obj := make(map[string]any, len(fields))
	for _, f := range fields {
		raw := values[f.Name]
		if isEmptyFieldInput(f, raw) {
			if f.Required {
				obj[f.Name] = typedEmptyValue(f.Type)
			} else {
				obj[f.Name] = nil
			}
			continue
		}
		parsed, err := parseFieldInput(f, raw)
		if err != nil {
			// Keep partial input rather than discarding what the user typed.
			obj[f.Name] = raw
			continue
		}
		obj[f.Name] = parsed
	}
	b, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// StripOptionalNulls removes top-level null keys from rawJSON when the
// matching schema field is optional and non-nullable.
func StripOptionalNulls(schemaRaw json.RawMessage, rawJSON string) string {
	trimmed := strings.TrimSpace(rawJSON)
	if trimmed == "" {
		return rawJSON
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return rawJSON
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return rawJSON
	}
	fields := Fields(schemaRaw)
	if len(fields) == 0 {
		return rawJSON
	}
	fieldByName := make(map[string]Field, len(fields))
	for _, f := range fields {
		fieldByName[f.Name] = f
	}
	changed := false
	for k, v := range obj {
		if v != nil {
			continue
		}
		if f, ok := fieldByName[k]; ok && !f.Required && !f.Nullable {
			delete(obj, k)
			changed = true
		}
	}
	if !changed {
		return rawJSON
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return rawJSON
	}
	return string(b)
}

func isNullableSchema(root, s map[string]any, depth int) bool {
	if s == nil || depth > 16 {
		return false
	}
	for _, t := range allowedTypes(s["type"]) {
		if t == "null" {
			return true
		}
	}
	for _, key := range []string{"anyOf", "oneOf"} {
		if branches, ok := s[key].([]any); ok {
			for _, entry := range branches {
				sub, ok := entry.(map[string]any)
				if !ok {
					continue
				}
				var nextDepth int
				sub, nextDepth = resolveRef(root, sub, depth+1)
				if isNullableSchema(root, sub, nextDepth) {
					return true
				}
			}
		}
	}
	return false
}

func isEmptyFieldInput(f Field, raw string) bool {
	if raw == "" {
		return true
	}
	if f.Type != "string" && f.Type != "" {
		return strings.TrimSpace(raw) == ""
	}
	return false
}

func typedEmptyValue(fieldType string) any {
	switch fieldType {
	case "integer", "number":
		return 0
	case "boolean":
		return false
	case "array":
		return []any{}
	case "object":
		return map[string]any{}
	case "null":
		return nil
	default:
		return ""
	}
}

func parseFieldInput(f Field, raw string) (any, error) {
	trimmed := strings.TrimSpace(raw)
	switch f.Type {
	case "boolean":
		b, err := strconv.ParseBool(trimmed)
		if err != nil {
			return nil, fmt.Errorf("%s: must be true or false", f.Name)
		}
		return b, nil
	case "integer":
		n, err := strconv.ParseInt(trimmed, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%s: must be an integer", f.Name)
		}
		return n, nil
	case "number":
		v, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
			return nil, fmt.Errorf("%s: must be a number", f.Name)
		}
		return v, nil
	case "object", "array":
		dec := json.NewDecoder(strings.NewReader(trimmed))
		dec.UseNumber()
		var parsed any
		if err := dec.Decode(&parsed); err != nil {
			return nil, fmt.Errorf("%s: invalid JSON (%v)", f.Name, err)
		}
		return parsed, nil
	case "null":
		if trimmed != "null" {
			return nil, fmt.Errorf("%s: must be null", f.Name)
		}
		return nil, nil
	default:
		return raw, nil
	}
}
