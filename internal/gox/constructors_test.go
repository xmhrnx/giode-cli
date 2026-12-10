package gox

import (
	"go/format"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestConstructorProperties(t *testing.T) {
	tests := []struct{ expression, call string }{
		{`<pAgInAtIoN onChange={changed} total={20}/>`, `gox_giode.Pagination(20).OnChange(changed)`},
		{`<accordion/>`, `gox_giode.Accordion()`},
		{`<input label="Search" placeholder="City"/>`, `gox_giode.Input.Text("City").Label("Search")`},
		{`<autoComplete options={cities} placeholder="City"/>`, `gox_giode.Input.AutoComplete("City", cities)`},
		{`<input.select options={cities}/>`, `gox_giode.Input.Select(gox_giode.Styles{}, cities...)`},
		{`<button label="Save" onClick={save}/>`, `gox_giode.Button("Save").OnClick(save)`},
		{`<canvas draw={paint}/>`, `gox_giode.Canvas(gox_giode.Styles{}, paint)`},
		{`<dialog open={&open}><button>Close</button></dialog>`, `gox_giode.Dialog(&open, func() gox_giode.Element { return gox_giode.Button("Close") })`},
		{`<tableCell>{value}</tableCell>`, `gox_giode.TableCell(gox_giode.Styles{}, value)`},
		{`<chart kind={kind} style={{Height: 200}}/>`, `gox_giode.Chart(kind).Style(gox_giode.Styles{Height: 200})`},
		{`<tabs props={style, a, b}/>`, `gox_giode.Tabs(style, a, b)`},
	}
	for _, tc := range tests {
		got, err := Generate(filepath.Join(t.TempDir(), "view.gox"), []byte("package sample\nvar view = "+tc.expression+"\n"), nil)
		if err != nil {
			t.Fatalf("%s: %v", tc.expression, err)
		}
		stripped := regexp.MustCompile(`/\*line [^*]*\*/`).ReplaceAll(got, nil)
		pretty, err := format.Source(stripped)
		if err != nil || !strings.Contains(strings.Join(strings.Fields(string(pretty)), " "), tc.call) {
			t.Errorf("%s: expected %s in %s", tc.expression, tc.call, pretty)
		}
	}
}

func TestConstructorScope(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "components.gox"), []byte(`package sample
func Other() any { return <text>abc</text> }
func Pagination() any { return 1 }
`), 0600); err != nil {
		t.Fatal(err)
	}
	src := `package sample
import ui "github.com/xmhrnx/giode/v2"
var mine = <pagination/>
var builtin = <UI.PAGINATION total={20}/>
`
	got, err := Generate(filepath.Join(dir, "view.gox"), []byte(src), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), "Pagination()") || !strings.Contains(string(got), "ui.Pagination(") || strings.Contains(string(got), "gox_giode") {
		t.Fatal(string(got))
	}
}

func TestConstructorPropertyErrors(t *testing.T) {
	for _, tc := range []struct{ expr, message string }{
		{`<pagination/>`, "needs total"},
		{`<pagination total={}/>`, "total needs a value"},
		{`<pagination props={2} total={3}/>`, "cannot combine positional"},
		{`<badge text="a">b</badge>`, "unexpected children"},
	} {
		_, err := Generate(filepath.Join(t.TempDir(), "view.gox"), []byte("package sample\nvar x = "+tc.expr+"\n"), nil)
		if err == nil || !strings.Contains(err.Error(), tc.message) {
			t.Errorf("%s: want %q, got %v", tc.expr, tc.message, err)
		}
	}
}

func TestLocalConstructorBindings(t *testing.T) {
	dir := t.TempDir()
	src := `package sample
import ui "github.com/xmhrnx/giode/v2"
type controls struct { Pagination func() int }
func custom(ui controls, Accordion func() int) {
	_ = <ui.Pagination/>
	_ = <Accordion/>
}
func nested() {
	_ = <button onClick={func(){ ui := controls{}; _ = <ui.Pagination/> }}>Go</button>
}
var normal = <ui.pagination total={4}/>
`
	got, err := Generate(filepath.Join(dir, "view.gox"), []byte(src), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, find := range []string{"ui.Pagination()", "Accordion()", "ui.Pagination("} {
		if !strings.Contains(string(got), find) {
			t.Errorf("missing %s in output: %s", find, got)
		}
	}
}

func TestForeignConstructorQualifier(t *testing.T) {
	const src = `package sample
import giode "example.com/foreign"
var widget = <giode.Pagination props={4}/>
`
	got, err := Generate(filepath.Join(t.TempDir(), "view.gox"), []byte(src), nil)
	if err != nil || strings.Contains(string(got), giodePath) || !strings.Contains(string(got), "giode.Pagination(") {
		t.Fatalf("%v: %s", err, got)
	}
}

func TestContentCallbacks(t *testing.T) {
	for _, tc := range []struct{ expr, want string }{
		{`<splitPane><text>Left</text><text>Right</text></splitPane>`, `gox_giode.SplitPane(func() gox_giode.Element { return gox_giode.Text("Left") }, func() gox_giode.Element { return gox_giode.Text("Right") })`},
		{`<pressable>{item}</pressable>`, `gox_giode.Pressable(func(gox_giode.PressState) gox_giode.Element { return item })`},
		{`<draggable payload={row}>{item}</draggable>`, `gox_giode.Draggable(row, func(gox_giode.DragState) gox_giode.Element { return item })`},
		{`<dropTarget>{item}</dropTarget>`, `gox_giode.DropTarget(func(gox_giode.DropState) gox_giode.Element { return item })`},
	} {
		got := compactChildCalls(t, "var widget = "+tc.expr)
		if !strings.Contains(got, tc.want) {
			t.Errorf("expected %s in %s", tc.want, got)
		}
	}
}

func TestUserInputNamespace(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "input.go"), []byte("package demo\nvar Input struct { Checkbox func() int }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	got, err := Generate(filepath.Join(dir, "view.gox"), []byte("package demo\nvar check = <Input.Checkbox/>\n"), nil)
	if err != nil || strings.Contains(string(got), giodeName) || !strings.Contains(string(got), "Input.Checkbox()") {
		t.Fatalf("%v: %s", err, got)
	}
}
