package gox

import (
	"slices"
	"strings"
)

// A child tag is contextual: <item> under an accordion and <item> under a
// menu describe different arguments. Elsewhere it remains a normal component.
type childSpec struct {
	name   string
	method string
	attrs  string
}

// List attributes in the same order as their Go arguments. A trailing shortcut
// decorates the menu row just created; it takes effect before the next row.
var componentChildren = map[string][]childSpec{
	"richeditor":         {{"suggest", "Suggest", "trigger source"}},
	"accordion":          {{"item", "Item", "title content"}},
	"tabs":               {{"tab", "", "label view props"}},
	"datagrid":           {{"column", "", "key title width minWidth align sortable filterable hidden format cell editor options aggregate"}},
	"combobox":           {{"option", "", "value label detail group icon keywords disabled"}},
	"multiselect":        {{"option", "", "value label detail group icon keywords disabled"}},
	"commandpalette":     {{"command", "", "id title group shortcut keywords icon disabled run"}},
	"newrouter":          {{"route", "", "path view"}},
	"input.select":       {{"option", "", "value"}},
	"input.segmented":    {{"option", "", "value"}},
	"input.autocomplete": {{"option", "", "value"}},
	"appshell":           {{"header", "", "height content style"}, {"navbar", "", "width content style"}, {"aside", "", "width content style"}, {"footer", "", "height content style"}, {"main", "", "content style"}},
	"responsive":         {{"breakpoint", "", "name maxWidth width view"}},
	"doctabs":            {{"tab", "Add", "id title tooltip modified icon pinned props"}},
	"menu": {
		{"item", "Item", "label onClick shortcut"},
		{"iconItem", "IconItem", "icon label onClick shortcut"},
		{"checkItem", "CheckItem", "label checked onClick shortcut"},
		{"radioItem", "RadioItem", "label selected onClick shortcut"},
		{"disabledItem", "DisabledItem", "label shortcut"},
		{"separator", "Separator", ""},
		{"subMenu", "SubMenu", "label menu shortcut"},
		{"iconSubMenu", "IconSubMenu", "icon label menu shortcut"},
	},
	"titlebar": {{"leading", "Leading", ""}, {"trailing", "Trailing", ""}},
}

func childParent(name string) string {
	if ctor, ok := LookupConstructor(name); ok {
		return strings.ToLower(ctor.Name)
	}
	return strings.TrimPrefix(strings.ToLower(name), "giode.")
}

func findChild(parent, name string) (childSpec, bool) {
	for _, spec := range componentChildren[childParent(parent)] {
		if strings.EqualFold(spec.name, name) {
			return spec, true
		}
	}
	return childSpec{}, false
}

// ChildTags lists the declarative children accepted directly inside parent.
func ChildTags(parent string) []Tag {
	var tags []Tag
	for _, spec := range componentChildren[childParent(parent)] {
		doc := "Adds an ordered argument to the enclosing component."
		if spec.method != "" {
			doc = "Calls `." + spec.method + "` on the enclosing component."
		}
		tags = append(tags, Tag{Name: spec.name, Doc: doc})
	}
	return tags
}

// ChildAttributes lists the named attributes a contextual child accepts.
func ChildAttributes(parent, child string) []string {
	spec, _ := findChild(parent, child)
	return strings.Fields(spec.attrs)
}

// tabArg emits a constructor argument, so shorthand tabs, existing Tab values
// and spread slices can be interleaved in their declaration order.
func (g *gen) tabArg(parent, kid *node) (string, bool, error) {
	if !strings.EqualFold(kid.tag, "tab") {
		return "", false, nil
	}
	ctor, _, ok := g.catalogTag(parent.tag, parent.at)
	if !ok || ctor.Name != "Tabs" {
		return "", false, nil
	}
	spec, _ := findChild(ctor.Name, kid.tag)
	args, _, err := g.childArguments("tabs", parent, kid, spec)
	return strings.Join(args, ", "), true, err
}

func (g *gen) childCall(parent, kid *node) (string, bool, error) {
	ctor, _, ok := g.catalogTag(parent.tag, parent.at)
	if !ok {
		return "", false, nil
	}
	spec, found := findChild(ctor.Name, kid.tag)
	if !found || spec.method == "" {
		return "", false, nil
	}
	args, shortcut, err := g.childArguments(childParent(ctor.Name), parent, kid, spec)
	if err != nil {
		return "", true, err
	}
	call := "." + spec.method + "(" + strings.Join(args, ", ") + ")"
	if shortcut != "" {
		call += ".Shortcut(" + shortcut + ")"
	}
	return call, true, nil
}

func (g *gen) childArguments(kind string, parent, kid *node, spec childSpec) (args []string, shortcut string, err error) {
	attrs := strings.Fields(spec.attrs)
	values := make(map[string]string, len(attrs))
	for _, attr := range kid.methods {
		if !slices.Contains(attrs, attr.name) {
			return nil, "", g.errorf(attr.part.at, "<%s> in <%s> has no %s attribute", kid.tag, parent.tag, attr.name)
		}
		if isEmptyGo(attr.part.code) {
			return nil, "", g.errorf(attr.part.at, "%s needs a value", attr.name)
		}
		values[attr.name] = g.expr(attr.part)
	}
	if kid.style != nil {
		return nil, "", g.errorf(kid.style.at, "<%s> in <%s> does not take style", kid.tag, parent.tag)
	}
	if kid.props != nil {
		if !slices.Contains(attrs, "props") || len(values) != 0 || len(kid.children) != 0 {
			return nil, "", g.errorf(kid.props.at, "<%s> in <%s> cannot use props with these arguments", kid.tag, parent.tag)
		}
		return []string{g.expr(*kid.props)}, "", nil
	}
	if kind == "titlebar" {
		args, err := g.kids(kid)
		return args, "", err
	}
	if len(kid.children) > 0 {
		if err := g.childBody(parent, kid, kind, spec.method, values); err != nil {
			return nil, "", err
		}
	}
	record := ""
	switch kind {
	case "tabs":
		record = "Tab"
	case "doctabs":
		record = "DocTab"
	}
	for _, name := range attrs {
		if name == "shortcut" || name == "props" {
			continue
		}
		value := values[name]
		if value == "" {
			if record == "DocTab" && name != "id" && name != "title" {
				continue
			}
			return nil, "", g.errorf(kid.at+1, "<%s> in <%s> needs %s", kid.tag, parent.tag, name)
		}
		if record != "" {
			field := methodName(name)
			if name == "id" {
				field = "ID"
			}
			value = field + ": " + value
		}
		args = append(args, value)
	}
	if record != "" {
		g.usedGiode = true
		args = []string{giodeName + "." + record + "{" + strings.Join(args, ", ") + "}"}
	}
	return args, values["shortcut"], nil
}

func (g *gen) childBody(parent, kid *node, kind, method string, values map[string]string) error {
	attr := ""
	switch {
	case kind == "accordion":
		attr = "content"
	case kind == "tabs":
		attr = "view"
	case method == "SubMenu" || method == "IconSubMenu":
		attr = "menu"
	}
	if attr == "" || values[attr] != "" || len(kid.children) != 1 || kid.children[0].kind == spreadPart {
		return g.errorf(kid.children[0].at, "unexpected children in <%s> inside <%s>", kid.tag, parent.tag)
	}
	kids, err := g.kids(kid)
	if err != nil {
		return err
	}
	body := kids[0]
	if attr != "menu" {
		// Tabs and accordion sections build their view only when shown.
		g.usedGiode = true
		body = "func() " + giodeName + ".Element { return " + body + " }"
	}
	values[attr] = body
	return nil
}
