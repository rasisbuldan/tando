package mcp

import (
	"reflect"
	"strconv"
	"strings"
)

// JSON Schemas generated from the Go types (spec 5.1: outputSchema from the Go structs; `data`
// allows additional properties). Input structs use tags: desc, min, max, maxLength, enum (a|b).

type schema = map[string]any

func jsonName(f reflect.StructField) (name string, omitempty bool, skip bool) {
	tag := f.Tag.Get("json")
	if tag == "-" || !f.IsExported() {
		return "", false, true
	}
	name, opts, _ := strings.Cut(tag, ",")
	if name == "" {
		name = f.Name
	}
	return name, strings.Contains(opts, "omitempty"), false
}

// schemaOf: the schema of type t. open: objects allow additional properties.
func schemaOf(t reflect.Type, open bool) schema {
	switch t.Kind() {
	case reflect.Pointer:
		return schemaOf(t.Elem(), open)
	case reflect.String:
		return schema{"type": "string"}
	case reflect.Bool:
		return schema{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return schema{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return schema{"type": "number"}
	case reflect.Slice, reflect.Array:
		it := schemaOf(t.Elem(), open)
		if t.Elem().Kind() == reflect.Pointer {
			it = nullable(it)
		}
		if t.Elem().Kind() == reflect.Slice {
			it = nullable(it)
		}
		return schema{"type": "array", "items": it}
	case reflect.Map:
		return schema{"type": "object", "additionalProperties": schemaOf(t.Elem(), open)}
	case reflect.Interface:
		return schema{}
	case reflect.Struct:
		props := schema{}
		var req []string
		for i := 0; i < t.NumField(); i++ {
			f := t.Field(i)
			if f.Anonymous && f.Type.Kind() == reflect.Struct {
				sub := schemaOf(f.Type, open)
				for k, v := range sub["properties"].(schema) {
					props[k] = v
				}
				if r, ok := sub["required"].([]string); ok {
					req = append(req, r...)
				}
				continue
			}
			name, omit, skip := jsonName(f)
			if skip {
				continue
			}
			p := schemaOf(f.Type, open)
			applyTags(p, f.Tag)
			props[name] = p
			if !omit || f.Tag.Get("required") == "true" {
				req = append(req, name)
			}
		}
		s := schema{"type": "object", "properties": props}
		if len(req) > 0 {
			s["required"] = req
		}
		if !open {
			s["additionalProperties"] = false
		}
		return s
	}
	return schema{}
}

func nullable(s schema) schema {
	if t, ok := s["type"].(string); ok {
		c := schema{}
		for k, v := range s {
			c[k] = v
		}
		c["type"] = []string{t, "null"}
		return c
	}
	return s
}

func applyTags(p schema, tag reflect.StructTag) {
	if d := tag.Get("desc"); d != "" {
		p["description"] = d
	}
	for _, k := range []string{"min", "max", "maxLength", "minLength"} {
		if v := tag.Get(k); v != "" {
			n, _ := strconv.Atoi(v)
			key := map[string]string{"min": "minimum", "max": "maximum", "maxLength": "maxLength", "minLength": "minLength"}[k]
			if p["type"] == "array" {
				key = map[string]string{"min": "minItems", "max": "maxItems"}[k]
			}
			p[key] = n
		}
	}
	if e := tag.Get("enum"); e != "" {
		vals := strings.Split(e, "|")
		if p["type"] == "array" {
			p["items"].(schema)["enum"] = vals
		} else {
			p["enum"] = vals
		}
	}
	if d := tag.Get("default"); d != "" {
		if n, err := strconv.Atoi(d); err == nil && p["type"] == "integer" {
			p["default"] = n
		} else if p["type"] == "boolean" {
			p["default"] = d == "true"
		} else {
			p["default"] = d
		}
	}
}

// inputSchema: a tool's arguments (closed: an unknown argument is invalid_arg)
func inputSchema(args any) schema {
	return schemaOf(reflect.TypeOf(args), false)
}

// outputSchema: the envelope with the tool's data type under data (open)
func outputSchema(data any) schema {
	env := schemaOf(reflect.TypeOf(Envelope{}), true)
	if data != nil {
		env["properties"].(schema)["data"] = schemaOf(reflect.TypeOf(data), true)
	}
	return env
}
