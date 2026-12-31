// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package pack

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"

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
	if err := rejectDuplicateKeys(data); err != nil {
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

// rejectDuplicateKeys walks the JSON token stream. encoding/json keeps the last
// of two equal keys silently, which would let a document say one thing and
// mean another, so a strict decoder must refuse it.
func rejectDuplicateKeys(data []byte) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	return walkValue(dec)
}

func walkValue(dec *json.Decoder) error {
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
			if err := walkValue(dec); err != nil {
				return err
			}
		}
	case '[':
		for dec.More() {
			if err := walkValue(dec); err != nil {
				return err
			}
		}
	}
	_, err = dec.Token()
	return err
}
