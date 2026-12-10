package gox

import (
	"bytes"
	"go/token"
	"reflect"
	"strings"
	"testing"
)

func TestFormat(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		src  string
		want string
	}{
		{
			name: "Go and structural children",
			src:  "package p\nfunc view(n int)any{ return<Stack  style = {{Gap:8+2}}><Text>{n+1}</TEXT><divider/></stack> }",
			want: "package p\n\nfunc view(n int) any {\n\treturn <Stack style={{Gap: 8 + 2}}>\n\t\t       <Text>{n + 1}</TEXT>\n\t\t       <divider />\n\t       </stack>\n}\n",
		},
		{
			name: "inline spread is kept compact",
			src: "package p\nfunc view() any {\n" +
				"return <stack style={{Gap: 6, Width: \"fill\"}}>{...children}</stack>\n}\n",
			want: "package p\n\nfunc view() any {\n" +
				"\treturn <stack style={{Gap: 6, Width: \"fill\"}}>{...children}</stack>\n}\n",
		},
		{
			name: "multiline spread aligns under opening tag",
			src: "package p\nfunc view() any {\n" +
				"\treturn <stack style={{Gap: 6, Width: \"fill\"}}>\n\t\t{...children}\n\t</stack>\n}\n",
			want: "package p\n\nfunc view() any {\n" +
				"\treturn <stack style={{Gap: 6, Width: \"fill\"}}>\n" +
				"\t\t       {...children}\n\t       </stack>\n}\n",
		},
		{
			name: "alignment after another tag on the same line",
			src:  "package p\nvar x = choose(<text>Hi</text>, <stack>\n{...children}\n</stack>)\n",
			want: "package p\n\nvar x = choose(<text>Hi</text>, <stack>\n" +
				"\t" + strings.Repeat(" ", len("var x = choose(<text>Hi</text>, ")) + "{...children}\n" +
				strings.Repeat(" ", len("var x = choose(<text>Hi</text>, ")) + "</stack>)\n",
		},
		{
			name: "single expression retains meaningful surrounding spaces",
			src:  "package p\nvar x=<row> {a+b} </row>",
			want: "package p\n\nvar x = <row> {a + b} </row>\n",
		},
		{
			name: "mixed content and escaped braces",
			src:  "package p\nvar x=<text>  h{a+b} 世界 {\"{\"}  {/* hi */}🙂</text>",
			want: "package p\n\nvar x = <text>  h{a + b} 世界 {\"{\"}  {/* hi */}🙂</text>\n",
		},
		{
			name: "multiline attributes stay aligned",
			src:  "package p\nvar x=<Widget\n disabled\n title=\"A\" range={1,2}\n/>",
			want: "package p\n\nvar x = <Widget\n\t        disabled\n\t        title=\"A\"\n\t        range={1, 2}\n        />\n",
		}, {name: "nested expressions raw string and comments",
			src: "package p\n" +
				"func view() any {\nreturn <row>\n" +
				"{pick(a<b,<text>Yes</text>,<text>No</text>)}\n" +
				"{...items(1,2)}\n" +
				"{/* keep this */}\n" +
				"{wrap(`a\n b`)}\n" +
				"<text props={title /* keep this too */}/>\n" +
				"</row>\n}\n",
		},
		{
			name: "nested Go blocks and markup",
			src: "package p\n" +
				"func view() any {\n return <Stack>{f(func()any {\n " +
				"return <Row><text props={x}/></Row>\n" +
				"})} <Visible if={a<b}><text>yes</text></Visible></Stack>\n}\n",
		},
		{
			name: "variadic and positional props",
			src:  "package p\nvar a=<Widget props={args...}/>; var b=<Widget props={1,2}/>",
		},
		{
			name: "meaningful spaces surrounding children",
			src:  "package p\nvar x=<row> <text>x</text> </row>",
			want: "package p\n\nvar x = <row> <text>x</text> </row>\n",
		},
		{
			name: "multiline style annotations and an existing placeholder prefix",
			src: "package p\n" +
				"const __gox_element_0 = `sample\n content`\n" +
				"var x = <text style={{\nGap: 3,\nColor:\"#fff\"\n}}>{__gox_element_0}</text>\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			input := []byte(tc.src)
			got, err := Format("view.gox", input)
			if err != nil {
				t.Fatal(err)
			}
			if tc.want != "" && string(got) != tc.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tc.want)
			}
			next, err := Format("view.gox", got)
			if err != nil || !bytes.Equal(next, got) {
				t.Fatalf("formatting twice changed the output (%v):\n%s\nthen:\n%s", err, got, next)
			}
			if want, actual := generatedTokens(t, input), generatedTokens(t, got); !reflect.DeepEqual(want, actual) {
				t.Errorf("formatting changed the Go produced by the compiler:\n%s\n\n%q\n\n%q", got, want, actual)
			}
		})
	}
}

func generatedTokens(t *testing.T, src []byte) []string {
	t.Helper()
	out, problems, err := check("view.gox", src, nil, false, "view.gox")
	if err != nil || len(problems) > 0 {
		t.Fatalf("translating GOX: %v, %v\n%s", err, problems, src)
	}
	items := make([]string, 0)
	sc := scanGo(string(out))
	for {
		_, tok, lit := sc.Scan()
		if tok == token.EOF {
			return items
		}
		if tok != token.COMMENT {
			items = append(items, tok.String()+" "+lit)
		}
	}
}

func TestFormatSyntaxErrors(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, src, want string }{
		{"markup", "package p\nvar x = <row></stack>", "closes <row>"},
		{"Go", "package p\nvar x = }", "expected"},
		{"expression", "package p\nvar x = <text>{a+}</text>", "expected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			out, err := Format("broken.gox", []byte(tc.src))
			if out != nil || err == nil || !strings.Contains(err.Error(), tc.want) || !strings.Contains(err.Error(), "broken.gox") {
				t.Fatalf("Format = %q, %v", out, err)
			}
		})
	}
}

func TestFormatLineComment(t *testing.T) {
	t.Parallel()
	const src = "package p\nvar x = <text>{// comment\n}Message</text>\n"
	out, err := Format("view.gox", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	want := "package p\n\nvar x = <text>{// comment\n}Message</text>\n"
	if string(out) != want {
		t.Fatalf("got %q, want %q", out, want)
	}
	next, err := Format("view.gox", out)
	if err != nil || !bytes.Equal(next, out) {
		t.Fatalf("formatting twice changed the output: %q, %v", next, err)
	}
}

func TestIndentGoWithColumnAlignment(t *testing.T) {
	t.Parallel()
	const src = "f(func() {\n\tcall()\n\n\tf(`one\n two`)\n})"
	const want = "f(func() {\n\t\t       call()\n\n\t\t       f(`one\n two`)\n\t       })"
	if got := indentGo(src, "\t       "); got != want {
		t.Fatalf("indentGo = %q, want %q", got, want)
	}
}
