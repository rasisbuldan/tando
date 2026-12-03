package mcp

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"
)

// J: a JSON value from the CLI, read without trusting its shape (T3: a compromised server can send
// anything). Every accessor checks the type; a wrong type reads as absent.
type J struct{ v any }

func parseJ(b []byte) (J, error) {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return J{}, err
	}
	return J{v}, nil
}

// parseLines: one JSON value per non-empty line; lines that do not parse are counted
func parseLines(b []byte) ([]J, int) {
	var out []J
	bad := 0
	for _, l := range bytes.Split(b, []byte("\n")) {
		l = bytes.TrimSpace(l)
		if len(l) == 0 {
			continue
		}
		j, err := parseJ(l)
		if err != nil {
			bad++
			continue
		}
		out = append(out, j)
	}
	return out, bad
}

func (j J) Get(k string) J {
	if m, ok := j.v.(map[string]any); ok {
		return J{m[k]}
	}
	return J{}
}

func (j J) Has(k string) bool {
	m, ok := j.v.(map[string]any)
	if !ok {
		return false
	}
	_, ok = m[k]
	return ok
}

func (j J) Arr() []J {
	a, ok := j.v.([]any)
	if !ok {
		return nil
	}
	out := make([]J, len(a))
	for i, x := range a {
		out[i] = J{x}
	}
	return out
}

func (j J) IsNull() bool { return j.v == nil }

// Str: a string value ("" otherwise)
func (j J) Str() string {
	s, _ := j.v.(string)
	return s
}

// Num: a finite number
func (j J) Num() (float64, bool) {
	n, ok := j.v.(json.Number)
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(string(n), 64)
	if err != nil || math.IsInf(f, 0) || math.IsNaN(f) {
		return 0, false
	}
	return f, true
}

// NumP: the number as a pointer (nil: absent)
func (j J) NumP() *float64 {
	if f, ok := j.Num(); ok {
		return &f
	}
	return nil
}

// Int: a whole number in int64 range
func (j J) Int() (int64, bool) {
	f, ok := j.Num()
	if !ok || f != math.Trunc(f) || f > 9e15 || f < -9e15 {
		return 0, false
	}
	return int64(f), true
}

func (j J) IntP() *int64 {
	if n, ok := j.Int(); ok {
		return &n
	}
	return nil
}

func (j J) I64() int64 {
	n, _ := j.Int()
	return n
}

func (j J) Bool() bool {
	b, _ := j.v.(bool)
	return b
}

func ptr[T any](v T) *T { return &v }
