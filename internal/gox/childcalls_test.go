package gox

import (
	"go/format"
	"regexp"
	"strings"
	"testing"
)

// Compare calls without source-location directives or layout from gofmt.
func compactChildCalls(t *testing.T, src string) string {
	t.Helper()
	out, err := Generate("examples.gox", []byte("package demo\n\n"+src), nil)
	if err != nil {
		t.Fatal(err)
	}
	noLines := regexp.MustCompile(`/\*line .*?\*/`).ReplaceAll(out, nil)
	pretty, err := format.Source(noLines)
	if err != nil {
		t.Fatal(err)
	}
	return strings.Join(strings.Fields(string(pretty)), " ")
}

func TestContextualChildren(t *testing.T) {
	tests := []struct {
		name, expr, call string
	}{
		{"accordion", `<accordion><ItEm title="First"><text>Hello</text></iTEM><item title={name} content={second}/></accordion>`,
			`.Item("First", func() gox_giode.Element { return gox_giode.Text("Hello") }).Item(name, second)`},
		{"tabs", `<tabs><tab label="Home">{view}</tab><tab props={other}/></tabs>`,
			`gox_giode.Tab{Label: "Home", View: func() gox_giode.Element { return view }}, other)`},
		{"mixed tab slices", `<tabs>{initial}{...middle}<tab props={last}/></tabs>`,
			`append(append(append([]gox_giode.Tab{}, initial), middle...), last)...`},
		{"doc tabs", `<docTabs><tab title={name} id="a" pinned={true} icon={icon}/></docTabs>`,
			`.Add(gox_giode.DocTab{ID: "a", Title: name, Icon: icon, Pinned: true})`},
		{"menu", `<menu><item onClick={open} label="Open" shortcut="Ctrl+O"/><separator/><subMenu label="More"><menu><iconItem icon={ic} label="Run" onClick={run}/></menu></subMenu></menu>`,
			`.Item("Open", open).Shortcut("Ctrl+O").Separator().SubMenu("More", gox_giode.Menu().IconItem(ic, "Run", run))`},
		{"other menu rows", `<menu><checkItem label="X" checked={c} onClick={x}/><radioItem label="Y" selected={s} onClick={y}/><disabledItem label="Busy"/><iconSubMenu icon={ic} label="More" menu={more}/></menu>`,
			`.CheckItem("X", c, x).RadioItem("Y", s, y).DisabledItem("Busy").IconSubMenu(ic, "More", more)`},
		{"columns", `<dataGrid source={source}><column key="city" title="City" sortable/></dataGrid>`,
			`DataGrid(source, []gox_giode.DataGridColumn{gox_giode.DataGridColumn{Key: "city", Title: "City", Sortable: true}})`},
		{"options", `<multiSelect placeholder="City"><option value="ber">Berlin</option></multiSelect>`,
			`MultiSelect("City").Options([]gox_giode.ComboOption{gox_giode.ComboOption{Value: "ber", Label: "Berlin"}}...)`},
		{"palette", `<commandPalette><command id="open" run={open}/></commandPalette>`, `CommandPalette(gox_giode.PaletteCommand{ID: "open", Run: open})`},
		{"routes", `<newRouter><route path="/"><text>Home</text></route></newRouter>`,
			`NewRouter(gox_giode.Route{Path: "/", View: func() gox_giode.Element { return gox_giode.Text("Home") }})`},
		{"suggestions", `<richEditor><suggest trigger={'@'} source={users}/><suggest trigger={'#'} source={issues}/></richEditor>`, `.Suggest('@', users).Suggest('#', issues)`},
		{"shell", `<appShell><main><text>Home</text></main></appShell>`, `AppShell(gox_giode.AppShellConfig{Main: gox_giode.Main(gox_giode.Text("Home"))})`},
		{"breakpoints", `<responsive><breakpoint maxWidth={640} view={small}/><breakpoint><text>Wide</text></breakpoint></responsive>`, `Responsive(gox_giode.Breakpoint{MaxWidth: 640, View: small}, gox_giode.Breakpoint{View: func() gox_giode.Element { return gox_giode.Text("Wide") }})`},
		{"title bar", `<titleBar props={win, "Title"}><leading>{a}{b}</leading><trailing>{...buttons}</trailing><leading>{c}</leading></titleBar>`,
			`.Leading(a, b).Trailing(buttons...).Leading(c)`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := compactChildCalls(t, "var control = "+tc.expr)
			if !strings.Contains(got, tc.call) {
				t.Errorf("expected %s in\n%s", tc.call, got)
			}
		})
	}
}

func TestCustomComponentKeepsItemChild(t *testing.T) {
	// A package may supply an ordinary component named Menu and an Item
	// function of its own. A captured child would silently change its call.
	got := compactChildCalls(t, `func Menu(child int) int { return child }
func Item() int { return 7 }
var result = <menu><item/></menu>`)
	if !strings.Contains(got, "Menu(Item())") {
		t.Fatalf("custom children were reinterpreted: %s", got)
	}
}

func TestContextualChildErrors(t *testing.T) {
	for _, tc := range []struct{ src, want string }{
		{`<appShell><main>{a}</main><main>{b}</main></appShell>`, "duplicate <main>"},
		{`<autoComplete options={choices}><option>One</option></autoComplete>`, "accepts options or child tags"},
		{`<accordion><item title="A"/></accordion>`, "needs content"},
		{`<tabs><tab label="A" view={fn}>{child}</tab></tabs>`, "unexpected children"},
		{`<tabs><tab props={t} label="A"/></tabs>`, "cannot use props"},
		{`<menu><item label="Open" onClick={}/></menu>`, "onClick needs a value"},
		{`<menu><item label="X" enabled={true}/></menu>`, "has no enabled attribute"},
		{`<menu><separator style={{Gap: 2}}/></menu>`, "does not take style"},
		{`<docTabs><tab title="A"/></docTabs>`, "needs id"},
	} {
		_, err := Generate("bad.gox", []byte("package demo\n\nvar x = "+tc.src), nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want %q", tc.src, err, tc.want)
		}
	}
}
