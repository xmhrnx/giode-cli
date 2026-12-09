package gox

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// style={{...}}: each Name: value pair is checked against the schema,
// and a string or number value becomes the Go its field takes:
// Padding: 16 gives Padding: gox_props.UniformInset(16), Width: "50%"
// gives WidthPct: 50, Align: "middle" is an error naming the values. Any
// other Go expression is kept as it is, for the compiler to check.

var number = regexp.MustCompile(`^[+-]?(\d[\d_]*(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)

// entry is one Name: value pair of a style, with its offset in the
// .gox source.
type entry struct {
	key, value string
	at, valAt  int
}

// styleFields returns the Go of style={{...}}'s fields.
func (g *gen) styleFields(p part) (string, error) {
	entries, err := g.splitStyle(p)
	if err != nil {
		return "", err
	}
	var out []string
	for _, e := range entries {
		f, ok := g.schema.Field(e.key)
		if !ok {
			msg := fmt.Sprintf("styles have no %s", e.key)
			if s := g.suggest(e.key); s != "" {
				msg += "; did you mean " + s + "?"
			}
			// A mistake in one field leaves the rest of the file's Go
			// whole, for editors; the field is left out.
			g.problems = append(g.problems, g.errorf(e.at, "%s", msg))
			continue
		}
		code, err := g.styleValue(f, e)
		if err != nil {
			g.problems = append(g.problems, err)
			continue
		}
		out = append(out, g.at(e.at)+code)
	}
	return strings.Join(out, ", "), nil
}

// suggest returns the field whose name is closest to name, if any is
// close.
func (g *gen) suggest(name string) string {
	best, bestD := "", 3
	for _, f := range g.schema.Fields {
		if strings.EqualFold(f.Name, name) {
			return f.Name
		}
		if d := distance(strings.ToLower(f.Name), strings.ToLower(name)); d < bestD {
			best, bestD = f.Name, d
		}
	}
	return best
}

// distance is the edit distance between a and b.
func distance(a, b string) int {
	prev := make([]int, len(b)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(a); i++ {
		cur := make([]int, len(b)+1)
		cur[0] = i
		for j := 1; j <= len(b); j++ {
			cost := 1
			if a[i-1] == b[j-1] {
				cost = 0
			}
			cur[j] = min(prev[j]+1, cur[j-1]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(b)]
}

// splitStyle splits a style's code at its top-level commas into Name:
// value pairs.
func (g *gen) splitStyle(p part) ([]entry, error) {
	code := p.code
	var entries []entry
	start, depth := 0, 0
	flush := func(end int) error {
		raw := code[start:end]
		text := strings.TrimSpace(raw)
		if isEmptyGo(text) {
			return nil
		}
		at := p.at + start + strings.Index(raw, text)
		colon := topLevelColon(text)
		if colon < 0 {
			return g.errorf(at, "style={{...}} takes Name: value pairs, as in style={{Gap: 8}}")
		}
		key := strings.TrimSpace(text[:colon])
		value := strings.TrimSpace(text[colon+1:])
		if key == "" || !isIdent(key) {
			return g.errorf(at, "%q isn't a style name", key)
		}
		if value == "" {
			return g.errorf(at, "%s has no value", key)
		}
		entries = append(entries, entry{key: key, value: value, at: at, valAt: at + strings.Index(text[colon+1:], value) + colon + 1})
		return nil
	}
	for i := 0; i < len(code); i++ {
		switch c := code[i]; c {
		case '"', '\'', '`':
			j := skipQuoted(code, i)
			i = j - 1
		case '/':
			if i+1 < len(code) && code[i+1] == '/' {
				if k := strings.IndexByte(code[i:], '\n'); k >= 0 {
					i += k
				} else {
					i = len(code)
				}
			} else if i+1 < len(code) && code[i+1] == '*' {
				if k := strings.Index(code[i+2:], "*/"); k >= 0 {
					i += k + 3
				}
			}
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ',':
			if depth == 0 {
				if err := flush(i); err != nil {
					return nil, err
				}
				start = i + 1
			}
		}
	}
	if err := flush(len(code)); err != nil {
		return nil, err
	}
	return entries, nil
}

// skipQuoted returns the offset after the literal starting at i.
func skipQuoted(s string, i int) int {
	q := s[i]
	for j := i + 1; j < len(s); j++ {
		switch {
		case s[j] == q:
			return j + 1
		case s[j] == '\\' && q != '`':
			j++
		}
	}
	return len(s)
}

// topLevelColon returns the offset of the first : outside brackets and
// literals, or -1.
func topLevelColon(s string) int {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '"', '\'', '`':
			i = skipQuoted(s, i) - 1
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		case ':':
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func isIdent(s string) bool {
	for i, r := range s {
		if !isIdentStart(r) && (i == 0 || r < '0' || r > '9') {
			return false
		}
	}
	return s != ""
}

// styleValue returns the Go of one field: the value converted when it's
// a string or number literal, or as written otherwise.
func (g *gen) styleValue(f *SchemaField, e entry) (string, error) {
	str, isStr := "", false
	if v, err := strconv.Unquote(e.value); err == nil && (e.value[0] == '"' || e.value[0] == '`') {
		str, isStr = v, true
	}
	isNum := number.MatchString(e.value)
	if !isStr && !isNum {
		// A Go expression. Scalars are converted to the field's type, so
		// an int variable can set Gap; other values are used as written.
		switch f.Kind {
		case "enum", "int", "float", "color", "string", "size", "ratio":
			if f.Type != "" {
				g.usedProps = true
				return e.key + ": " + propsName + "." + f.Type + "(" + g.at(e.valAt) + e.value + ")", nil
			}
		}
		return e.key + ": " + g.at(e.valAt) + e.value, nil
	}
	bad := func(format string, args ...any) (string, error) {
		return "", g.errorf(e.valAt, "%s: %s", e.key, fmt.Sprintf(format, args...))
	}
	takes := func() (string, error) {
		return bad("takes %s", kindDescription(f))
	}
	quoted := strconv.Quote(str)
	switch f.Kind {
	case "enum":
		if !isStr {
			return takes()
		}
		for _, v := range f.Values {
			if v.Value == str {
				return e.key + ": " + quoted, nil
			}
		}
		return bad("%q isn't one of %s", str, valueList(f))
	case "int":
		if !isNum || strings.ContainsAny(e.value, ".eE") {
			return takes()
		}
		return e.key + ": " + e.value, nil
	case "float":
		if !isNum {
			return takes()
		}
		return e.key + ": " + e.value, nil
	case "color", "string":
		if !isStr {
			return takes()
		}
		return e.key + ": " + quoted, nil
	case "size":
		switch {
		case isNum && !strings.ContainsAny(e.value, ".eE"):
			return e.key + ": " + e.value, nil
		case isStr && str == "fill":
			return e.key + ": -1", nil
		case isStr && strings.HasSuffix(str, "%"):
			n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(str, "%")))
			if err != nil || n < 0 {
				return takes()
			}
			return e.key + "Pct: " + strconv.Itoa(n), nil
		}
		return takes()
	case "ratio":
		if isNum {
			return e.key + ": " + e.value, nil
		}
		w, h, ok := strings.Cut(str, "/")
		a, err1 := strconv.ParseFloat(strings.TrimSpace(w), 64)
		b, err2 := strconv.ParseFloat(strings.TrimSpace(h), 64)
		if !ok || err1 != nil || err2 != nil || b == 0 {
			return takes()
		}
		return e.key + ": " + strconv.FormatFloat(a/b, 'g', -1, 64), nil
	case "inset", "corners":
		var parts []string
		if isNum {
			parts = []string{e.value}
		} else {
			parts = strings.Fields(str)
		}
		if len(parts) < 1 || len(parts) > 4 {
			return takes()
		}
		n := make([]int, len(parts))
		for k, s := range parts {
			v, err := strconv.Atoi(s)
			if err != nil {
				return takes()
			}
			n[k] = v
		}
		// CSS's shorthand: the first value, then each missing one from
		// its opposite.
		for len(n) < 4 {
			switch len(n) {
			case 1:
				n = append(n, n[0])
			case 2:
				n = append(n, n[0])
			case 3:
				n = append(n, n[1])
			}
		}
		g.usedProps = true
		if f.Kind == "corners" {
			if n[0] == n[1] && n[1] == n[2] && n[2] == n[3] {
				return fmt.Sprintf("%s: %s.UniformCorners(%d)", e.key, propsName, n[0]), nil
			}
			return fmt.Sprintf("%s: %s.Corners{TopLeft: %d, TopRight: %d, BottomRight: %d, BottomLeft: %d}", e.key, propsName, n[0], n[1], n[2], n[3]), nil
		}
		switch {
		case n[0] == 0 && n[1] == 0 && n[2] == 0 && n[3] == 0:
			return e.key + ": " + propsName + ".NoInset", nil
		case n[0] == n[1] && n[1] == n[2] && n[2] == n[3]:
			return fmt.Sprintf("%s: %s.UniformInset(%d)", e.key, propsName, n[0]), nil
		}
		return fmt.Sprintf("%s: %s.Inset{Top: %d, Right: %d, Bottom: %d, Left: %d}", e.key, propsName, n[0], n[1], n[2], n[3]), nil
	case "shadow":
		if !isStr {
			return takes()
		}
		parts := strings.Fields(str)
		if len(parts) < 4 || len(parts) > 5 {
			return takes()
		}
		n := make([]int, len(parts)-1)
		for k, s := range parts[:len(parts)-1] {
			v, err := strconv.Atoi(s)
			if err != nil {
				return takes()
			}
			n[k] = v
		}
		spread := 0
		if len(n) == 4 {
			spread = n[3]
		}
		g.usedProps = true
		return fmt.Sprintf("%s: %s.BoxShadow{X: %d, Y: %d, Blur: %d, Spread: %d, Color: %q}", e.key, propsName, n[0], n[1], n[2], spread, parts[len(parts)-1]), nil
	case "span":
		g.usedProps = true
		if isNum {
			if strings.ContainsAny(e.value, ".eE") {
				return takes()
			}
			return fmt.Sprintf("%s: %s.Cell(%s, 1)", e.key, propsName, e.value), nil
		}
		f2 := strings.Fields(strings.ReplaceAll(str, "/", " / "))
		switch {
		case len(f2) == 2 && f2[0] == "span":
			if v, err := strconv.Atoi(f2[1]); err == nil {
				return fmt.Sprintf("%s: %s.Span(%d)", e.key, propsName, v), nil
			}
		case len(f2) == 4 && f2[1] == "/" && f2[2] == "span":
			s, err1 := strconv.Atoi(f2[0])
			v, err2 := strconv.Atoi(f2[3])
			if err1 == nil && err2 == nil {
				return fmt.Sprintf("%s: %s.Cell(%d, %d)", e.key, propsName, s, v), nil
			}
		case len(f2) == 1:
			if s, err := strconv.Atoi(f2[0]); err == nil {
				return fmt.Sprintf("%s: %s.Cell(%d, 1)", e.key, propsName, s), nil
			}
		}
		return takes()
	case "transition":
		if !isStr {
			return takes()
		}
		parts := strings.Fields(str)
		if len(parts) < 1 || len(parts) > 2 {
			return takes()
		}
		d, err := time.ParseDuration(parts[0])
		if err != nil {
			return takes()
		}
		easing := ""
		if len(parts) == 2 {
			easing = parts[1]
			ok := false
			for _, v := range f.Values {
				ok = ok || v.Value == easing
			}
			if !ok {
				return bad("%q isn't one of %s", easing, valueList(f))
			}
		}
		g.usedProps = true
		if easing == "" {
			return fmt.Sprintf("%s: %s.Transition{Duration: %d}", e.key, propsName, d), nil
		}
		return fmt.Sprintf("%s: %s.Transition{Duration: %d, Easing: %q}", e.key, propsName, d, easing), nil
	case "transform":
		if !isStr {
			return takes()
		}
		code, ok := transform(str)
		if !ok {
			return takes()
		}
		g.usedProps = true
		return e.key + ": " + propsName + ".Transform{" + code + "}", nil
	case "gradient":
		if !isStr {
			return takes()
		}
		parts := strings.Split(str, ",")
		if len(parts) < 3 {
			return takes()
		}
		angle, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(parts[0]), "deg"), 32)
		if err != nil {
			return takes()
		}
		args := []string{strconv.FormatFloat(angle, 'g', -1, 32)}
		for _, c := range parts[1:] {
			args = append(args, strconv.Quote(strings.TrimSpace(c)))
		}
		g.usedProps = true
		return e.key + ": " + propsName + ".Linear(" + strings.Join(args, ", ") + ")", nil
	}
	return takes()
}

var transformFn = regexp.MustCompile(`^\s*(rotate|scale|scaleX|scaleY|translate|translateX|translateY)\(([^)]*)\)`)

// transform turns "rotate(45) scale(1.2) translate(4, 8)" into a
// Transform's fields.
func transform(s string) (string, bool) {
	var fields []string
	for strings.TrimSpace(s) != "" {
		m := transformFn.FindStringSubmatch(s)
		if m == nil {
			return "", false
		}
		s = s[len(m[0]):]
		var args []string
		for _, a := range strings.Split(m[2], ",") {
			a = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(a), "deg"))
			if !number.MatchString(a) {
				return "", false
			}
			args = append(args, a)
		}
		one := len(args) == 1
		switch {
		case m[1] == "rotate" && one:
			fields = append(fields, "Rotate: "+args[0])
		case m[1] == "scale" && one:
			fields = append(fields, "Scale: "+args[0])
		case m[1] == "scale" && len(args) == 2:
			fields = append(fields, "ScaleX: "+args[0], "ScaleY: "+args[1])
		case m[1] == "scaleX" && one:
			fields = append(fields, "ScaleX: "+args[0])
		case m[1] == "scaleY" && one:
			fields = append(fields, "ScaleY: "+args[0])
		case m[1] == "translate" && len(args) == 2:
			fields = append(fields, "TranslateX: "+args[0], "TranslateY: "+args[1])
		case m[1] == "translateX" && one:
			fields = append(fields, "TranslateX: "+args[0])
		case m[1] == "translateY" && one:
			fields = append(fields, "TranslateY: "+args[0])
		default:
			return "", false
		}
	}
	return strings.Join(fields, ", "), len(fields) > 0
}

// valueList lists an enum's values for messages: "start", "center" or
// "end".
func valueList(f *SchemaField) string {
	q := make([]string, len(f.Values))
	for i, v := range f.Values {
		q[i] = strconv.Quote(v.Value)
	}
	if len(q) < 2 {
		return strings.Join(q, "")
	}
	return strings.Join(q[:len(q)-1], ", ") + " or " + q[len(q)-1]
}

// Takes says what the field takes: "a whole number", or the enum's
// values.
func (f *SchemaField) Takes() string { return kindDescription(f) }

// kindDescription says what a field takes, for messages.
func kindDescription(f *SchemaField) string {
	switch f.Kind {
	case "enum":
		return valueList(f)
	case "int":
		return "a whole number"
	case "float":
		return "a number"
	case "color":
		return `a color: "#1e88e5" or "theme.primary"`
	case "string":
		return "a string"
	case "size":
		return `a whole number, "fill" or a percentage, "50%"`
	case "ratio":
		return `a number or "width/height", "16/9"`
	case "inset":
		return `a number, or "top right bottom left" (1 to 4 numbers, as CSS)`
	case "corners":
		return `a number, or "topLeft topRight bottomRight bottomLeft" (1 to 4 numbers)`
	case "shadow":
		return `"x y blur color" or "x y blur spread color"`
	case "span":
		return `a start, "span n" or "start / span n"`
	case "transition":
		return `"200ms" or "200ms ease-out"`
	case "transform":
		return `"rotate(45)", "scale(1.2)", "translate(4, 8)" and the like`
	case "gradient":
		return `"angle, color, color..."`
	}
	return "a Go expression"
}
