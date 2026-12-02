package bundleview

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// shapeKind is the JSON type a Check field must have.
type shapeKind int

const (
	shapeObject shapeKind = iota
	shapeList
	shapeString
	shapeBool
	shapeInt
	shapeTime
	// shapeAnyObject is any JSON object, such as a finding's evidence.
	shapeAnyObject
)

// shape is the expected JSON of one value of kgwctl's Check report.
type shape struct {
	kind   shapeKind
	fields map[string]shapeField // shapeObject, keyed by foldKey
	elem   *shape                // shapeList
}

// shapeField is one known field; only a field Go writes as a pointer may be null.
type shapeField struct {
	name     string
	shape    *shape
	nullable bool
}

func obj(fields ...shapeField) *shape {
	m := make(map[string]shapeField, len(fields))
	for _, f := range fields {
		m[foldKey(f.name)] = f
	}
	return &shape{kind: shapeObject, fields: m}
}

func list(elem *shape) *shape { return &shape{kind: shapeList, elem: elem} }

func field(name string, s *shape) shapeField { return shapeField{name: name, shape: s} }
func nullable(name string, s *shape) shapeField {
	return shapeField{name: name, shape: s, nullable: true}
}

var (
	shString    = &shape{kind: shapeString}
	shBool      = &shape{kind: shapeBool}
	shInt       = &shape{kind: shapeInt}
	shTime      = &shape{kind: shapeTime}
	shAnyObject = &shape{kind: shapeAnyObject}
)

// checkShape is the JSON of kgwctl's Check report (internal/view.Check). A
// test pins it to view.Check without importing the cluster packages here.
var checkShape = func() *shape {
	ref := obj(field("group", shString), field("kind", shString), field("namespace", shString), field("name", shString))
	nextSteps := list(obj(field("description", shString), field("command", shString), field("note", shString)))
	fix := obj(field("title", shString), field("target", ref), field("create", shBool), field("path", shString),
		field("yaml", shString), field("basis", shString))
	finding := obj(field("id", shString), field("code", shString), field("slug", shString), field("severity", shString),
		nullable("resource", ref), field("message", shString), field("detail", shString), nullable("since", shTime),
		field("group", shString), field("evidence", shAnyObject), field("nextSteps", nextSteps), nullable("fix", fix))
	check := obj(field("name", shString), field("ok", shBool), field("pending", shBool), field("unavailable", shString),
		field("error", shString), field("detail", shString),
		nullable("hold", obj(field("until", shTime), field("count", shInt), field("reason", shString))))
	install := obj(
		field("install", obj(field("id", shString), field("namespace", shString), field("name", shString), field("version", shString))),
		field("state", shString),
		field("counts", obj(field("error", shInt), field("warning", shInt), field("info", shInt))),
		field("findings", list(finding)),
		field("groups", list(obj(field("id", shString), nullable("cause", ref), field("findings", list(shString))))),
		field("checks", list(check)))
	observed := obj(field("id", shString), field("install", shString), field("code", shString), field("severity", shString),
		nullable("resource", ref), field("message", shString), field("detail", shString), field("firstSeen", shTime),
		nullable("clearedAt", shTime), nullable("lostAt", shTime),
		field("severities", list(obj(field("severity", shString), field("at", shTime)))),
		field("evidence", shAnyObject), field("nextSteps", nextSteps), nullable("fix", fix))
	return obj(
		field("context", shString),
		field("generatedAt", shTime),
		field("installs", list(install)),
		field("incomplete", list(obj(field("input", shString), field("state", shString), field("reason", shString)))),
		nullable("observation", obj(field("startedAt", shTime), field("endedAt", shTime), field("stopReason", shString),
			field("observed", list(observed)))),
		nullable("producer", obj(field("kgwctl", shString), field("snellius", shString))),
	)
}()

// foldKey folds a field name as encoding/json matches it, case-insensitively.
func foldKey(s string) string { return strings.ToLower(strings.ToUpper(s)) }

// validateShape checks data against s as a token stream, so it builds no
// decoded tree: a known field has its JSON type, null only where Go writes a
// pointer, and is not named twice in any case, since encoding/json lets the
// last one win. In each object the schema defines, no name repeats exactly,
// known or not. Unknown fields and evidence are skipped, contents unchecked.
func validateShape(data []byte, s *shape) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	tok, err := d.Token()
	if err != nil {
		return err
	}
	return validateValue(d, tok, s, "item")
}

func validateValue(d *json.Decoder, tok json.Token, s *shape, path string) error {
	wrong := func(want string) error { return fmt.Errorf("%s: want %s, got %s", path, want, tokenKind(tok)) }
	switch s.kind {
	case shapeObject:
		if tok != json.Delim('{') {
			return wrong("an object")
		}
		// exact holds every name; bound holds the known fields names bind to, in any case.
		exact, bound := map[string]bool{}, map[string]bool{}
		for d.More() {
			kt, err := d.Token()
			if err != nil {
				return err
			}
			name := kt.(string)
			key := foldKey(name)
			f, known := s.fields[key]
			if exact[name] || known && bound[key] {
				return fmt.Errorf("%s: field %q repeats", path, name)
			}
			exact[name], bound[key] = true, known
			vt, err := d.Token()
			if err != nil {
				return err
			}
			switch {
			case !known:
				err = skipValue(d, vt)
			case vt == nil && f.nullable:
			default:
				err = validateValue(d, vt, f.shape, path+"."+f.name)
			}
			if err != nil {
				return err
			}
		}
		_, err := d.Token()
		return err
	case shapeList:
		if tok != json.Delim('[') {
			return wrong("a list")
		}
		for i := 0; d.More(); i++ {
			vt, err := d.Token()
			if err != nil {
				return err
			}
			if err := validateValue(d, vt, s.elem, fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
		_, err := d.Token()
		return err
	case shapeAnyObject:
		if tok != json.Delim('{') {
			return wrong("an object")
		}
		return skipValue(d, tok)
	case shapeString:
		if _, ok := tok.(string); !ok {
			return wrong("a string")
		}
	case shapeBool:
		if _, ok := tok.(bool); !ok {
			return wrong("a boolean")
		}
	case shapeInt:
		if n, ok := tok.(json.Number); !ok || !isInt(n) {
			return wrong("an integer")
		}
	case shapeTime:
		str, ok := tok.(string)
		if !ok {
			return wrong("an RFC 3339 time")
		}
		if _, err := time.Parse(time.RFC3339, str); err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
	}
	return nil
}

func isInt(n json.Number) bool {
	_, err := n.Int64()
	return err == nil
}

// skipValue reads the rest of the value that starts with tok.
func skipValue(d *json.Decoder, tok json.Token) error {
	for depth := 0; ; {
		switch tok {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			return nil
		}
		var err error
		if tok, err = d.Token(); err != nil {
			return err
		}
	}
}

// tokenKind names the JSON type of tok for an error.
func tokenKind(tok json.Token) string {
	switch t := tok.(type) {
	case nil:
		return "null"
	case json.Delim:
		if t == '{' {
			return "an object"
		}
		return "a list"
	case string:
		return "a string"
	case bool:
		return "a boolean"
	case json.Number:
		return "a number"
	}
	return "an unknown token"
}
