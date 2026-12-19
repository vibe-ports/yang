// SPDX-License-Identifier: BSD-3-Clause
// Ported from libyang v5.8.6 src/ly_common.c, src/xml.h, src/xml.c, src/tree_schema.c, src/context.c and src/tree_data.c (BSD-3-Clause, © CESNET).

package data

// Test-only adapter for the two opaque value branches. The caller owns the
// immutable captures and the cumulative allowance, including all rescans.
type nativePrefixPay func(uint64) error

type nativePrefixToken struct {
	length int
	prefix bool
	next   int
	rc     nativeStatus
}

const (
	nativeInvalid nativeStatus = 3
	nativeUnequal nativeStatus = 11
)

// ly_getutf8 accepts four-byte encodings down to U+1000. Pay before
// inspecting each byte, including a bad continuation, never its suffix.
func (pay nativePrefixPay) character(s string, at int) (rune, int, error) {
	if err := pay(1); err != nil {
		return 0, 0, err
	}
	c := rune(s[at])
	var width int
	switch {
	case c < 0x80:
		if c != 0 && c < 0x20 && c != 9 && c != 10 && c != 13 {
			return 0, 0, nil
		}
		return c, 1, nil
	case c&0xe0 == 0xc0:
		c, width = c&31, 2
	case c&0xf0 == 0xe0:
		c, width = c&15, 3
	case c&0xf8 == 0xf0:
		c, width = c&7, 4
	default:
		return 0, 0, nil
	}
	for i := 1; i < width; i++ {
		if i >= len(s)-at {
			return 0, 0, nil
		}
		if err := pay(1); err != nil {
			return 0, 0, err
		}
		b := s[at+i]
		if b&0xc0 != 0x80 {
			return 0, 0, nil
		}
		c = c<<6 | rune(b&63)
	}
	if width == 2 && c < 0x80 || width == 3 && (c < 0x800 || c >= 0xd800 && c < 0xe000 || c > 0xfffd) || width == 4 && (c < 0x1000 || c > 0x10ffff) {
		return 0, 0, nil
	}
	return c, width, nil
}

// is_xmlqnamestartchar and is_xmlqnamechar (xml.h:33-51).
func nativePrefixName(c rune, continuation bool) bool {
	if continuation && (c == '-' || c == '.' || c >= '0' && c <= '9' || c == 0xb7 ||
		c >= 0x300 && c <= 0x36f || c >= 0x203f && c <= 0x2040) {
		return true
	}
	return c >= 'a' && c <= 'z' || c == '_' || c >= 'A' && c <= 'Z' ||
		c >= 0xc0 && c <= 0x2ff && c != 0xd7 && c != 0xf7 ||
		c >= 0x370 && c <= 0x1fff && c != 0x37e || c == 0x200c || c == 0x200d ||
		c >= 0x2070 && c <= 0x218f || c >= 0x2c00 && c <= 0x2fef ||
		c >= 0x3001 && c <= 0xd7ff || c >= 0xf900 && c <= 0xfdcf ||
		c >= 0xfdf0 && c <= 0xfffd || c >= 0x10000 && c <= 0xeffff
}

// ly_value_prefix_next with an explicit end. A leading zero terminates
// even this form. A zero encountered later goes through ly_getutf8.
func (pay nativePrefixPay) scan(s string, begin int) (nativePrefixToken, error) {
	if begin < 0 || begin > len(s) {
		return nativePrefixToken{next: -1, rc: nativeInvalid}, nil
	}
	empty := nativePrefixToken{next: -1}
	start := -1
	for at := begin; at < len(s); {
		c, n, err := pay.character(s, at)
		if err != nil {
			return nativePrefixToken{}, err
		}
		if n == 0 || c == 0 {
			if at == begin && n == 1 {
				return empty, nil
			}
			return nativePrefixToken{next: -1, rc: nativeInvalid}, nil
		}
		switch {
		case start < 0:
			if nativePrefixName(c, false) {
				start = at
			}
		case c == ':':
			if start != begin {
				return nativePrefixToken{length: start - begin, next: start}, nil
			}
			next := at + n
			if next == len(s) {
				next = -1
			}
			return nativePrefixToken{length: at - begin, prefix: true, next: next}, nil
		case !nativePrefixName(c, true):
			start = -1
		}
		at += n
	}
	empty.length = len(s) - begin
	return empty, nil
}

type nativePrefixNamespace struct{ prefix, uri string }
type nativePrefixModule struct {
	name, namespace, revision string
	implemented, latest       bool
}
type nativePrefixValue struct {
	text       string
	xml        bool
	context    int
	namespaces []nativePrefixNamespace // nil differs from an allocated, empty set
	modules    []nativePrefixModule
}

type nativePrefixResult struct {
	rc      nativeStatus
	code    nativeStatus
	context int
	message string
}

// Compare two spans without allocating the mixed-format canonical string.
func (pay nativePrefixPay) same(a, b string) (bool, error) {
	if len(a) != len(b) {
		return false, nil
	}
	for i := 0; i < len(a); i++ {
		if err := pay(2); err != nil {
			return false, err
		}
		if a[i] != b[i] {
			return false, nil
		}
	}
	return true, nil
}

// lyxml_ns_get searches backwards. ly_xml_resolve_prefix then searches
// implemented modules before falling back to LYS_MOD_LATEST_REV.
func (pay nativePrefixPay) resolve(v *nativePrefixValue, prefix string) (*nativePrefixModule, error) {
	for i := len(v.namespaces) - 1; i >= 0; i-- {
		if err := pay(1); err != nil {
			return nil, err
		}
		entry := &v.namespaces[i]
		ok, err := pay.same(entry.prefix, prefix)
		if err != nil {
			return nil, err
		}
		if !ok {
			continue
		}
		for pass := 0; pass < 2; pass++ {
			for j := range v.modules {
				if err := pay(1); err != nil {
					return nil, err
				}
				m := &v.modules[j]
				match, err := pay.same(m.namespace, entry.uri)
				if err != nil {
					return nil, err
				}
				if match && (pass == 0 && m.implemented || pass == 1 && m.latest) {
					return m, nil
				}
			}
		}
		break
	}
	return nil, nil
}

// lyxml_value_compare scans left first. Resolve both sides with non-nil
// data before testing either result, even if the first is unresolved.
func (pay nativePrefixPay) xmlEqual(a, b *nativePrefixValue) (bool, error) {
	i, j := 0, 0
	for i >= 0 && j >= 0 {
		x, err := pay.scan(a.text, i)
		if err != nil || x.rc != nativeOK {
			return false, err
		}
		y, err := pay.scan(b.text, j)
		if err != nil || y.rc != nativeOK || x.prefix != y.prefix {
			return false, err
		}
		left, right := a.text[i:i+x.length], b.text[j:j+y.length]
		if x.prefix {
			lm, err := pay.resolve(a, left)
			if err != nil {
				return false, err
			}
			rm, err := pay.resolve(b, right)
			if err != nil || lm == nil || rm == nil {
				return false, err
			}
			match, err := pay.same(lm.name, rm.name)
			if err != nil || !match {
				return false, err
			}
			left, right = lm.revision, rm.revision
		}
		match, err := pay.same(left, right)
		if err != nil || !match {
			return false, err
		}
		i, j = x.next, y.next
	}
	return i == j, nil
}

// lyd_compare_single_value. Only the XML side of a mixed pair uses
// strchr. Preserve LY_ENOT and the independent ly_resolve_prefix LOGARG.
func (pay nativePrefixPay) compare(a, b *nativePrefixValue) (nativePrefixResult, error) {
	if err := pay(0); err != nil {
		return nativePrefixResult{}, err
	}
	result := nativePrefixResult{rc: nativeUnequal}
	equal, err := pay.values(a, b, &result)
	if err != nil {
		return nativePrefixResult{}, err
	}
	if err = pay(0); err != nil {
		return nativePrefixResult{}, err
	}
	if equal {
		result.rc = nativeOK
	}
	return result, nil
}

func (pay nativePrefixPay) values(a, b *nativePrefixValue, result *nativePrefixResult) (bool, error) {
	if a.xml && b.xml {
		return pay.xmlEqual(a, b)
	}
	if b.xml {
		a, b = b, a
	}
	if a.xml {
		for i := 0; i < len(a.text); i++ {
			if err := pay(1); err != nil {
				return false, err
			}
			if a.text[i] != ':' {
				continue
			}
			if i == 0 {
				result.code, result.context = nativeInvalid, a.context
				result.message = "Invalid argument prefix_len (ly_resolve_prefix())."
				return false, nil
			}
			m, err := pay.resolve(a, a.text[:i])
			if err != nil || m == nil || len(b.text) < len(m.name) {
				return false, err
			}
			ok, err := pay.same(m.name, b.text[:len(m.name)])
			if err != nil || !ok {
				return false, err
			}
			return pay.same(a.text[i:], b.text[len(m.name):])
		}
	}
	return pay.same(a.text, b.text)
}
