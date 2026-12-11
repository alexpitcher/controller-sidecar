package junos

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"strings"
)

// node is one XML element of a reply, by local name: Junos puts a different
// namespace on each reply (it carries the release number), so names are
// matched without one. Text is trimmed: Junos pads values with line breaks.
type node struct {
	Name string
	Attr map[string]string
	Text string
	Kids []*node
}

// parseXML reads one XML document into a tree.
func parseXML(b []byte) (*node, error) {
	d := xml.NewDecoder(bytes.NewReader(b))
	d.Strict = false
	var stack []*node
	var root *node
	for {
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("junos: reply is not XML: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			n := &node{Name: t.Name.Local}
			for _, a := range t.Attr {
				if n.Attr == nil {
					n.Attr = map[string]string{}
				}
				n.Attr[a.Name.Local] = a.Value
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.Kids = append(p.Kids, n)
			} else if root == nil {
				root = n
			}
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) > 0 {
				n := stack[len(stack)-1]
				n.Text = strings.TrimSpace(n.Text)
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) > 0 {
				stack[len(stack)-1].Text += string(t)
			}
		}
	}
	if root == nil {
		return nil, fmt.Errorf("junos: reply has no XML element")
	}
	return root, nil
}

// kids returns the direct children with a name. Every method is safe on nil.
func (n *node) kids(name string) []*node {
	if n == nil {
		return nil
	}
	var out []*node
	for _, k := range n.Kids {
		if k.Name == name {
			out = append(out, k)
		}
	}
	return out
}

// at follows a path of child names, taking the first match at each step.
func (n *node) at(path ...string) *node {
	for _, p := range path {
		if n == nil {
			return nil
		}
		var next *node
		for _, k := range n.Kids {
			if k.Name == p {
				next = k
				break
			}
		}
		n = next
	}
	return n
}

// text is the trimmed text at a path; "" when the element is absent.
func (n *node) text(path ...string) string {
	if m := n.at(path...); m != nil {
		return m.Text
	}
	return ""
}

// has reports whether the element at a path exists.
func (n *node) has(path ...string) bool { return n.at(path...) != nil }

// find returns every descendant with a name, in document order. It does not
// look inside a match: a list inside a list of the same name is not flattened.
func (n *node) find(name string) []*node {
	if n == nil {
		return nil
	}
	var out []*node
	var walk func(*node)
	walk = func(m *node) {
		for _, k := range m.Kids {
			if k.Name == name {
				out = append(out, k)
				continue
			}
			walk(k)
		}
	}
	walk(n)
	return out
}

// first is the first descendant with a name, or nil.
func (n *node) first(name string) *node {
	if n == nil {
		return nil
	}
	for _, k := range n.Kids {
		if k.Name == name {
			return k
		}
		if m := k.first(name); m != nil {
			return m
		}
	}
	return nil
}

// escape makes text safe as XML character data, and nothing more: only "&",
// "<" and ">" are replaced. A line break, a quote and every other character
// are sent as they are. The standard escaper writes a line break as the
// character reference "&#xA;", which a vJunos-switch 24.4R2 did not take for
// a line break: two configuration statements arrived as one line (lab,
// 2026-12-11). Characters XML cannot carry at all are dropped.
func escape(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == '&':
			b.WriteString("&amp;")
		case r == '<':
			b.WriteString("&lt;")
		case r == '>':
			b.WriteString("&gt;")
		case r == '\n' || r == '\t' || r >= 0x20 && r != 0xFFFE && r != 0xFFFF:
			b.WriteRune(r)
		}
	}
	return b.String()
}
