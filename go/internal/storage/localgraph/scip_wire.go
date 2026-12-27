// SPDX-License-Identifier: MIT
// Copyright (c) 2025-2026 eshu-hq

package localgraph

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
)

const scipRoleDefinition int32 = 0x1

type scipDescriptorSuffix int

const (
	scipSuffixUnspecified scipDescriptorSuffix = iota
	scipSuffixNamespace
	scipSuffixType
	scipSuffixTerm
	scipSuffixMethod
	scipSuffixTypeParameter
	scipSuffixParameter
	scipSuffixMeta
	scipSuffixMacro
)

type scipDescriptor struct {
	name   string
	suffix scipDescriptorSuffix
}

type scipWireIndex struct {
	ToolName  string
	Documents []scipWireDocument
}

type scipWireDocument struct {
	RelativePath string
	Occurrences  []scipWireOccurrence
}

type scipWireOccurrence struct {
	Range           []int32
	HasTypedLine    bool
	TypedStartLine  int32
	Symbol          string
	SymbolRoles     int32
	hasLegacyRange  bool
	legacyStartLine int32
}

func (o scipWireOccurrence) startLine0() (int32, bool) {
	if o.HasTypedLine {
		if o.TypedStartLine < 0 {
			return 0, false
		}
		return o.TypedStartLine, true
	}
	if o.hasLegacyRange {
		if o.legacyStartLine < 0 {
			return 0, false
		}
		return o.legacyStartLine, true
	}
	if len(o.Range) >= 3 && o.Range[0] >= 0 {
		return o.Range[0], true
	}
	return 0, false
}

func isLocalSCIPSymbol(sym string) bool {
	return strings.HasPrefix(sym, "local ")
}

func scipWireErr(n int) error {
	return fmt.Errorf("decode scip protobuf: %w", protowire.ParseError(n))
}

func scipVarintToInt32(u uint64) int32 {
	if u > math.MaxInt32 {
		// Standard proto3 two's-complement negative int32 values are sign-extended
		// to 64 bits; map out-of-range values to -1 so callers reject negative lines.
		return -1
	}
	return int32(u)
}

func decodeSCIPWireIndex(b []byte) (scipWireIndex, error) {
	var idx scipWireIndex
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return scipWireIndex{}, scipWireErr(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return scipWireIndex{}, scipWireErr(m)
			}
			b = b[m:]
			tool, err := decodeSCIPMetadataToolName(v)
			if err != nil {
				return scipWireIndex{}, err
			}
			if tool != "" {
				idx.ToolName = tool
			}
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return scipWireIndex{}, scipWireErr(m)
			}
			b = b[m:]
			doc, err := decodeSCIPWireDocument(v)
			if err != nil {
				return scipWireIndex{}, err
			}
			idx.Documents = append(idx.Documents, doc)
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return scipWireIndex{}, scipWireErr(m)
			}
			b = b[m:]
		}
	}
	return idx, nil
}

func decodeSCIPMetadataToolName(b []byte) (string, error) {
	var tool string
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return "", scipWireErr(n)
		}
		b = b[n:]
		if num == 2 && typ == protowire.BytesType {
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return "", scipWireErr(m)
			}
			b = b[m:]
			name, err := decodeSCIPToolInfoName(v)
			if err != nil {
				return "", err
			}
			if name != "" {
				tool = name
			}
			continue
		}
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return "", scipWireErr(m)
		}
		b = b[m:]
	}
	return tool, nil
}

func decodeSCIPToolInfoName(b []byte) (string, error) {
	var name string
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return "", scipWireErr(n)
		}
		b = b[n:]
		if num == 1 && typ == protowire.BytesType {
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return "", scipWireErr(m)
			}
			b = b[m:]
			name = s
			continue
		}
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return "", scipWireErr(m)
		}
		b = b[m:]
	}
	return name, nil
}

func decodeSCIPWireDocument(b []byte) (scipWireDocument, error) {
	var doc scipWireDocument
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return scipWireDocument{}, scipWireErr(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return scipWireDocument{}, scipWireErr(m)
			}
			b = b[m:]
			doc.RelativePath = s
		case num == 2 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return scipWireDocument{}, scipWireErr(m)
			}
			b = b[m:]
			occ, err := decodeSCIPWireOccurrence(v)
			if err != nil {
				return scipWireDocument{}, err
			}
			doc.Occurrences = append(doc.Occurrences, occ)
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return scipWireDocument{}, scipWireErr(m)
			}
			b = b[m:]
		}
	}
	return doc, nil
}

func decodeSCIPWireOccurrence(b []byte) (scipWireOccurrence, error) {
	var occ scipWireOccurrence
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return scipWireOccurrence{}, scipWireErr(n)
		}
		b = b[n:]
		switch {
		case num == 1 && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return scipWireOccurrence{}, scipWireErr(m)
			}
			b = b[m:]
			for len(v) > 0 {
				u, k := protowire.ConsumeVarint(v)
				if k < 0 {
					return scipWireOccurrence{}, scipWireErr(k)
				}
				v = v[k:]
				occ.Range = append(occ.Range, scipVarintToInt32(u))
			}
		case num == 1 && typ == protowire.VarintType:
			u, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return scipWireOccurrence{}, scipWireErr(m)
			}
			b = b[m:]
			occ.Range = append(occ.Range, scipVarintToInt32(u))
		case num == 2 && typ == protowire.BytesType:
			s, m := protowire.ConsumeString(b)
			if m < 0 {
				return scipWireOccurrence{}, scipWireErr(m)
			}
			b = b[m:]
			occ.Symbol = s
		case num == 3 && typ == protowire.VarintType:
			u, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return scipWireOccurrence{}, scipWireErr(m)
			}
			b = b[m:]
			occ.SymbolRoles = scipVarintToInt32(u & math.MaxInt32)
		case (num == 8 || num == 9) && typ == protowire.BytesType:
			v, m := protowire.ConsumeBytes(b)
			if m < 0 {
				return scipWireOccurrence{}, scipWireErr(m)
			}
			b = b[m:]
			line, err := decodeSCIPTypedRangeLine(v)
			if err != nil {
				return scipWireOccurrence{}, err
			}
			occ.HasTypedLine = true
			occ.TypedStartLine = line
		default:
			m := protowire.ConsumeFieldValue(num, typ, b)
			if m < 0 {
				return scipWireOccurrence{}, scipWireErr(m)
			}
			b = b[m:]
		}
	}
	if len(occ.Range) == 3 || len(occ.Range) == 4 {
		occ.hasLegacyRange = true
		occ.legacyStartLine = occ.Range[0]
	}
	return occ, nil
}

// decodeSCIPTypedRangeLine decodes field 1 (line / start_line) of SCIP
// SingleLineRange (field 8) and MultiLineRange (field 9).
func decodeSCIPTypedRangeLine(b []byte) (int32, error) {
	var line int32
	for len(b) > 0 {
		num, typ, n := protowire.ConsumeTag(b)
		if n < 0 {
			return 0, scipWireErr(n)
		}
		b = b[n:]
		if num == 1 && typ == protowire.VarintType {
			u, m := protowire.ConsumeVarint(b)
			if m < 0 {
				return 0, scipWireErr(m)
			}
			b = b[m:]
			line = scipVarintToInt32(u)
			continue
		}
		m := protowire.ConsumeFieldValue(num, typ, b)
		if m < 0 {
			return 0, scipWireErr(m)
		}
		b = b[m:]
	}
	return line, nil
}

// parseSCIPSymbolDescriptors parses a global SCIP symbol string per the SCIP
// symbol grammar (`<scheme> <manager> <package> <version> <descriptors>`).
func parseSCIPSymbolDescriptors(sym string) ([]scipDescriptor, error) {
	if sym == "" || !utf8.ValidString(sym) {
		return nil, errors.New("invalid scip symbol")
	}
	if isLocalSCIPSymbol(sym) {
		return nil, errors.New("local scip symbol")
	}
	pos := 0
	for field := 0; field < 4; field++ {
		next, ok := consumeSCIPSpaceEscapedToken(sym, pos)
		if !ok {
			return nil, fmt.Errorf("missing scip symbol header field %d", field)
		}
		pos = next
	}
	if pos >= len(sym) {
		return nil, errors.New("missing scip descriptors")
	}

	var descs []scipDescriptor
	for pos < len(sym) {
		ch := sym[pos]
		switch ch {
		case '(':
			end := strings.IndexByte(sym[pos+1:], ')')
			if end < 0 {
				return nil, errors.New("unclosed parameter descriptor")
			}
			name := sym[pos+1 : pos+1+end]
			descs = append(descs, scipDescriptor{name: name, suffix: scipSuffixParameter})
			pos += end + 2
		case '[':
			end := strings.IndexByte(sym[pos+1:], ']')
			if end < 0 {
				return nil, errors.New("unclosed type parameter descriptor")
			}
			name := sym[pos+1 : pos+1+end]
			descs = append(descs, scipDescriptor{name: name, suffix: scipSuffixTypeParameter})
			pos += end + 2
		default:
			name, next, ok := consumeSCIPIdentifier(sym, pos)
			if !ok || next >= len(sym) {
				return nil, errors.New("invalid scip descriptor identifier")
			}
			pos = next
			switch sym[pos] {
			case '/':
				descs = append(descs, scipDescriptor{name: name, suffix: scipSuffixNamespace})
				pos++
			case '.':
				descs = append(descs, scipDescriptor{name: name, suffix: scipSuffixTerm})
				pos++
			case '#':
				descs = append(descs, scipDescriptor{name: name, suffix: scipSuffixType})
				pos++
			case ':':
				descs = append(descs, scipDescriptor{name: name, suffix: scipSuffixMeta})
				pos++
			case '!':
				descs = append(descs, scipDescriptor{name: name, suffix: scipSuffixMacro})
				pos++
			case '(':
				closeIdx := strings.Index(sym[pos+1:], ").")
				if closeIdx < 0 {
					return nil, errors.New("unclosed scip method disambiguator")
				}
				descs = append(descs, scipDescriptor{name: name, suffix: scipSuffixMethod})
				pos += closeIdx + 3
			default:
				return nil, fmt.Errorf("unexpected scip descriptor suffix %q", sym[pos])
			}
		}
	}
	if len(descs) == 0 {
		return nil, errors.New("empty scip descriptors")
	}
	return descs, nil
}

func consumeSCIPSpaceEscapedToken(s string, pos int) (int, bool) {
	if pos >= len(s) || s[pos] == ' ' {
		return 0, false
	}
	for pos < len(s) {
		if s[pos] == ' ' {
			if pos+1 < len(s) && s[pos+1] == ' ' {
				pos += 2
				continue
			}
			return pos + 1, true
		}
		pos++
	}
	return 0, false
}

func consumeSCIPIdentifier(s string, pos int) (string, int, bool) {
	if pos >= len(s) {
		return "", 0, false
	}
	if s[pos] == '`' {
		pos++
		var b strings.Builder
		for pos < len(s) {
			if s[pos] == '`' {
				if pos+1 < len(s) && s[pos+1] == '`' {
					b.WriteByte('`')
					pos += 2
					continue
				}
				return b.String(), pos + 1, b.Len() > 0
			}
			b.WriteByte(s[pos])
			pos++
		}
		return "", 0, false
	}
	start := pos
	for pos < len(s) {
		c := s[pos]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') ||
			c == '_' || c == '+' || c == '-' || c == '$' {
			pos++
			continue
		}
		break
	}
	if pos == start {
		return "", 0, false
	}
	return s[start:pos], pos, true
}
