// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"

	"gopkg.in/yaml.v3"
)

// ErrDecode wraps every failure to turn bytes into a valid Pack.
var ErrDecode = errors.New("decode correlation pack")

// Decode strictly parses one pack document (YAML or JSON), applies defaults,
// and validates it. A document whose first non-space byte is '{' is parsed as
// JSON, anything else as YAML. Unknown fields, duplicate keys, trailing data,
// and a second YAML document are all errors.
func Decode(data []byte) (Pack, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return Pack{}, fmt.Errorf("%w: empty document", ErrDecode)
	}
	var (
		p   Pack
		err error
	)
	if trimmed[0] == '{' {
		p, err = decodeJSON(trimmed)
	} else {
		p, err = decodeYAML(trimmed)
	}
	if err != nil {
		return Pack{}, fmt.Errorf("%w: %w", ErrDecode, err)
	}
	p = p.Normalized()
	if err := p.Validate(); err != nil {
		return Pack{}, fmt.Errorf("%w: %w", ErrDecode, err)
	}
	return p, nil
}

func decodeYAML(data []byte) (Pack, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var p Pack
	if err := dec.Decode(&p); err != nil {
		return Pack{}, err
	}
	var extra yaml.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return Pack{}, errors.New("unexpected second yaml document")
	}
	return p, nil
}

func decodeJSON(data []byte) (Pack, error) {
	if err := checkJSONKeys(data); err != nil {
		return Pack{}, err
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p Pack
	if err := dec.Decode(&p); err != nil {
		return Pack{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Pack{}, errors.New("unexpected data after json document")
	}
	return p, nil
}

// checkJSONKeys walks the JSON token stream against the Pack type and rejects
// what encoding/json would accept silently: a repeated key (it keeps the last)
// and a key that matches a struct field only case-insensitively (it matches
// tags with strings.EqualFold, so "API_VERSION" or "TIE_POLICY" would bind and
// even overwrite "tie_policy"). Struct keys must equal a json tag exactly, the
// same rule yaml.v3 KnownFields and the JSON Schema enforce.
func checkJSONKeys(data []byte) error {
	return walkValue(json.NewDecoder(bytes.NewReader(data)), reflect.TypeFor[Pack]())
}

// walkValue consumes one JSON value. t is the Go type it decodes into, or nil
// when unknown, in which case only duplicate keys are checked.
func walkValue(dec *json.Decoder, t reflect.Type) error {
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	tok, err := dec.Token()
	if err != nil {
		return err
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch delim {
	case '{':
		if err := walkObject(dec, t); err != nil {
			return err
		}
	case '[':
		var elem reflect.Type
		if t != nil && (t.Kind() == reflect.Slice || t.Kind() == reflect.Array) {
			elem = t.Elem()
		}
		for dec.More() {
			if err := walkValue(dec, elem); err != nil {
				return err
			}
		}
	}
	_, err = dec.Token()
	return err
}

func walkObject(dec *json.Decoder, t reflect.Type) error {
	var (
		fields map[string]reflect.Type
		elem   reflect.Type
	)
	switch {
	case t == nil:
	case t.Kind() == reflect.Struct:
		fields = jsonFields(t)
	case t.Kind() == reflect.Map:
		elem = t.Elem()
	}
	seen := map[string]struct{}{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return err
		}
		key, _ := keyTok.(string)
		if _, dup := seen[key]; dup {
			return fmt.Errorf("duplicate json key %q", key)
		}
		seen[key] = struct{}{}
		child := elem
		if fields != nil {
			ft, known := fields[key]
			if !known {
				return fmt.Errorf("unknown json field %q", key)
			}
			child = ft
		}
		if err := walkValue(dec, child); err != nil {
			return err
		}
	}
	return nil
}

// jsonFields maps each exact json tag name of a struct to its field type.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	fields := make(map[string]reflect.Type, t.NumField())
	for i := range t.NumField() {
		name, _, _ := strings.Cut(t.Field(i).Tag.Get("json"), ",")
		if name == "" || name == "-" {
			continue
		}
		fields[name] = t.Field(i).Type
	}
	return fields
}
