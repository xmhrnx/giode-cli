package gox

import (
	"errors"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const sample = `package main

import "github.com/xmhrnx/giode/v2"

func view(n int, items []giode.Element, add giode.Element) giode.Element {
	if n < 3 && n<4 {
		n++
	}
	ch := make(chan int, 1)
	ch <- 1
	<-ch
	return <stack style={{Gap: 16}}>
		<text style={{FontSize: 48}}>{n}</text>
		<text>Count: {n} (100%)</text>
		<Card props={"Totals"} style={giode.Styles{Gap: 4}}>
			<text>
				Many
				lines
			</text>
			{...items}
			{add}
		</Card>
		{/* a comment */}
		{add}
		<row>Plain text</row>
		<row>Braces {"{"}here{"}"}</row>
		<divider/>
		<icon style={{Width: 24}}>home</icon>
	</stack>
}

func Card(title string, st giode.Styles, children ...giode.Element) giode.Element {
	return <box style={st}>{...children}</box>
}

func list(items []giode.Element) giode.Element {
	return <stack>{...items}</stack>
}

func nested(show bool) giode.Element {
	return <stack>{pick(show, <text>yes</text>, <text>no</text>)}</stack>
}

func pick(b bool, x, y giode.Element) giode.Element {
	if b {
		return x
	}
	return y
}
`

// fakeGiode stands in for Giode's root package, with the signatures the
// generated code calls.
const fakeGiode = `package giode

import "image"

type Element interface{ Layout() }

type el struct{}

func (el) Layout() {}

type Styles struct{ Gap, FontSize, Width int; Display string }

func Box(st Styles, children ...Element) Element   { return el{} }
func Row(st Styles, children ...Element) Element   { return el{} }
func Stack(st Styles, children ...Element) Element { return el{} }
func Grid(st Styles, children ...Element) Element  { return el{} }
func Text(s string, st ...Styles) Element          { return el{} }
func Icon(name string, st ...Styles) Element       { return el{} }
func Divider(st ...Styles) Element                 { return el{} }
func Image(img image.Image, st ...Styles) Element  { return el{} }

type button struct{ el }

func Button(label string, st ...Styles) *button           { return &button{} }
func (b *button) OnClick(fn func()) *button              { return b }
func (b *button) OnChange(fn func(string)) *button       { return b }

var Input = struct{ Text func(string, ...Styles) *button }{Text: Button}

type Painter struct{}

func Canvas(st Styles, draw func(p *Painter)) Element { return el{} }
`

func TestGenerateCompiles(t *testing.T) {
	if testing.Short() {
		t.Skip("runs go vet")
	}
	root := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("giode/go.mod", "module github.com/xmhrnx/giode/v2\n\ngo 1.22\n")
	write("giode/giode.go", fakeGiode)
	write("app/go.mod", "module app\n\ngo 1.22\n\nrequire github.com/xmhrnx/giode/v2 v2.0.0\n\nreplace github.com/xmhrnx/giode/v2 => ../giode\n")
	write("app/main.go", "package main\n\nfunc main() { _ = view(0, nil, nil); _ = list(nil); _ = nested(true) }\n")
	write("app/view.gox", strings.NewReplacer("<stack", "<sTaCk", "</stack>", "</STACK>", "<Card", "<cArD", "</Card>", "</caRD>").Replace(sample))
	write("app/tools/helper.gox", "package widgets\nfunc FooBar() int { return 42 }")
	write("app/qualified.gox", "package main\n import api \"app/tools\"\nvar answer = <ApI.fOoBaR/>\nvar v = <VISIBLE if={true}><DivIDer/></visIBLE>")
	write("app/paint.gox", `package main

import "github.com/xmhrnx/giode/v2"

func paint() giode.Element {
	return <canvas style={{Width: 10}} props={func(p *giode.Painter) {}}/>
}
`)
	write("app/controls.gox", `package main

import "github.com/xmhrnx/giode/v2"

var globalButton = <BUTTON>Top</button>

func controls(n int) giode.Element {
	button := <Button style={{Width: 30}} onClick={func() { n++ }}>Add {n}</BUTTON>
	_ = []giode.Element{<button>Slice</button>, pick(true, <button>A</button>, <button>B</button>)}
	_ = map[string]giode.Element{"map": <button>Map</button>}
	out := make(chan giode.Element, 1)
	out <- <button>Send</button>
	_ = <-out
	_ = 1<<n
	_ = <giode.Input.Text props={"Name"} onChange={func(value string) {}} />
	v := struct{ Pane func() giode.Element }{Pane: func() giode.Element { return <button>Pane</button> }}
	_ = <v.Pane />
	<button>Expression statement</button>
	return button
}
`)
	app := filepath.Join(root, "app")
	work := t.TempDir()
	overlay, err := Overlay(app, work, nil)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "vet", "-overlay="+overlay, ".")
	cmd.Dir = app
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off", "GOPROXY=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go vet: %v\n%s", err, out)
	}

	// The compiler's errors name the .gox file's lines and columns, after
	// text and after other elements.
	write("app/bad.gox", "package main\n\nfunc bad(n int) any {\n\treturn <stack><divider/><text>N {n.x}</text>{n.y}</stack>\n}\n")
	if overlay, err = Overlay(app, work, nil); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command("go", "build", "-overlay="+overlay, "-o", os.DevNull, ".")
	cmd.Dir = app
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	if err == nil {
		t.Fatal("go build passed with bad.gox")
	}
	for _, want := range []string{"bad.gox:4:37: n.x undefined", "bad.gox:4:49: n.y undefined"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("go build's output lacks %q:\n%s", want, out)
			break
		}
	}
}

func TestGenerateOutput(t *testing.T) {
	out, err := Generate("view.gox", []byte(sample), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := string(out)
	if f, _ := format.Source(out); string(f) != got {
		t.Error("the generated file isn't gofmt-formatted")
	}
	for _, want := range []string{
		"// Code generated by giode generate from view.gox. DO NOT EDIT.\n",
		"//line view.gox:1\npackage main\n",
		"gox_giode \"github.com/xmhrnx/giode/v2\"",
		"gox_fmt \"fmt\"",
		// Comparisons and channel operations stay Go.
		"if n < 3 && n < 4 {",
		"ch <- 1",
		"<-ch",
		"gox_giode.Stack(gox_giode.Styles{",
		"Gap: 16}",
		"gox_fmt.Sprint(",
		`gox_fmt.Sprintf("Count: %v (100%%)"`,
		`"Totals"`,
		`gox_giode.Text("Many lines")`,
		`gox_giode.Text("Plain text")`,
		`gox_giode.Text("Braces {here}")`,
		"gox_giode.Divider()",
		`gox_giode.Icon("home", gox_giode.Styles{`,
		"children...)",
		"items...)",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("output lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "a comment") {
		t.Error("a {/* comment */} child was kept")
	}
	// Lines stay where they were: the second function starts on the
	// same line as in the .gox file, through the line directives.
	if !strings.Contains(got, "//line view.gox:2\n") {
		t.Errorf("no line directive after the imports:\n%s", got)
	}
}

func TestGenerateErrors(t *testing.T) {
	for _, c := range []struct{ src, want string }{
		{"package p\n\nvar x = <stack onclick={f}/>\n", "x.gox:3:16: unknown attribute onclick"},
		{"package p\n\nvar x = <stack></row>\n", "x.gox:3:16: </row> closes <stack>"},
		{"package p\n\nvar x = <button onClick={f} onClick={g}/>", "onClick given twice"},
		{"package p\n\nvar x = <visible onClick={f}/>", "<visible> takes only if={...}"},

		{"package p\n\nvar x = <text><divider/></text>\n", "<text> takes text and {expressions}, not elements"},
		{"package p\n\nvar x = <stack>\n", "<stack> isn't closed"},
		{"package p\n\nvar x = <>hi</>\n", "fragments"},
		{"package p\n\nvar x = <image/>\n", "<image> needs props={...}"},
		{"package p\n\nvar x = <stack style={a} style={b}/>\n", "style given twice"},
		{"package p\n\nvar x = <stack>a } b</stack>\n", `} in text`},
		{"package p\n\nvar x = <stack props={1}/>\n", "<stack> doesn't take props"},
	} {
		_, err := Generate("x.gox", []byte(c.src), nil)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: error %v, want %q", c.src, err, c.want)
		}
	}
	// Go mistakes are reported in the .gox file too.
	_, err := Generate("x.gox", []byte("package p\n\nfunc f() {\n\treturn <stack>{a b}</stack>\n}\n"), nil)
	if err == nil || !strings.Contains(err.Error(), "x.gox:4:") {
		t.Errorf("a Go syntax error inside an element: %v", err)
	}
	var e *Error
	_, err = Generate("x.gox", []byte("package p\n\nvar x = <image/>\n"), nil)
	if !errors.As(err, &e) || e.Line != 3 {
		t.Errorf("error %#v, want an *Error on line 3", err)
	}
}

func TestJSXText(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"Hello ", "Hello "},
		{"\n\t\tHello\n\t", "Hello"},
		{"\n\t\tMany\n\t\tlines\n\t", "Many lines"},
		{" a  b ", " a  b "},
		{"\n\n\t\n", ""},
	} {
		if got := jsxText(c.in); got != c.want {
			t.Errorf("jsxText(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestOutputName(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"view.gox", "view_gox.go"},
		{"a/view.gox", filepath.Join("a", "view_gox.go")},
		{"view_test.gox", "view_gox_test.go"},
		{"view_windows.gox", "view_gox_windows.go"},
		{"view_linux_amd64.gox", "view_gox_linux_amd64.go"},
		{"view_linux_amd64_test.gox", "view_gox_linux_amd64_test.go"},
		{"view_arm64.gox", "view_gox_arm64.go"},
		{"windows.gox", "windows_gox.go"},
		{"my_view.gox", "my_view_gox.go"},
	} {
		if got := OutputName(c.in); got != c.want {
			t.Errorf("OutputName(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestOverlayLeavesSourcesAlone(t *testing.T) {
	dir := t.TempDir()
	gox := filepath.Join(dir, "view.gox")
	out := filepath.Join(dir, "view_gox.go")
	src := "package p\n\nvar x = <stack/>\n"
	if err := os.WriteFile(gox, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	// Hidden and vendor folders are left alone.
	for _, d := range []string{".git", "vendor", "testdata"} {
		os.MkdirAll(filepath.Join(dir, d), 0o755)
		os.WriteFile(filepath.Join(dir, d, "x.gox"), []byte("not go"), 0o644)
	}
	if _, err := Overlay(dir, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatalf("unexpected sibling: %v", err)
	}
	// A hand-written file in the way isn't overwritten.
	os.WriteFile(gox, []byte(src), 0o644)
	os.WriteFile(out, []byte("package p\n"), 0o644)
	if _, err := Overlay(dir, t.TempDir(), nil); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(out); string(b) != "package p\n" {
		t.Errorf("view_gox.go = %q", b)
	}
}
