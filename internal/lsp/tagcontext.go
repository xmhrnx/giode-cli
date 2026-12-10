package lsp

import "strings"

// A tag can contain Go expressions, which can in turn contain more tags.
// Track those boundaries up to the cursor even while the document is incomplete.
type markupScope struct {
	kind byte // '<' in an opening tag, '>' among its children, '{' in Go
	name string
}

func markupAt(src string, off int) (scope, parent markupScope) {
	stack := []markupScope{{kind: '{'}}
	for i := 0; i < off; {
		top := &stack[len(stack)-1]
		c := src[i]
		switch {
		case top.kind != '>' && (c == '"' || c == '\'' || c == '`'):
			i = skipLiteral(src, i)
			if i > off {
				return markupScope{}, markupScope{}
			}
		case top.kind != '>' && (strings.HasPrefix(src[i:], "//") || strings.HasPrefix(src[i:], "/*")):
			i = skipComment(src, i)
			if i > off {
				return markupScope{}, markupScope{}
			}
		case c == '{':
			stack = append(stack, markupScope{kind: '{'})
			i++
		case top.kind == '{' && c == '}' && len(stack) > 1:
			stack = stack[:len(stack)-1]
			i++
		case top.kind == '<' && strings.HasPrefix(src[i:], "/>"):
			stack = stack[:len(stack)-1]
			i += 2
		case top.kind == '<' && c == '>':
			top.kind = '>'
			i++
		case top.kind == '>' && i+1 < off && strings.HasPrefix(src[i:], "</"):
			end := strings.IndexByte(src[i+2:off], '>')
			if end == -1 {
				return
			}
			stack = stack[:len(stack)-1]
			i += 3 + end
		case top.kind != '<' && c == '<' && i+1 < off:
			name, end := tagName(src, i+1)
			_, _, ok := tagAt(src, end)
			if name != "" && (top.kind == '>' || ok) {
				stack = append(stack, markupScope{kind: '<', name: name})
				i = end
			} else {
				i++
			}
		default:
			i++
		}
	}
	if len(stack) > 1 {
		parent = stack[len(stack)-2]
	}
	return stack[len(stack)-1], parent
}
