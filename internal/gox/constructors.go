package gox

import "strings"

// Constructor describes a framework tag. Params holds the constructor's named
// arguments in Go order, independently of the order used in the opening tag.
// StyleIndex is -1 when the function does not take a style. Variadic names an
// optional slice of final arguments, excluding a variadic style.
type Constructor struct {
	Name, Result       string
	Aliases, Params    []string
	StyleIndex         int
	StyleRequired      bool
	Variadic           string
	Text, Child, State string
	ChildView          bool
	Fluent, Void       []string
}

func constructor(name, signature, result, fluent, void string) Constructor {
	c := Constructor{Name: name, Result: result, StyleIndex: -1, Fluent: strings.Fields(fluent), Void: strings.Fields(void)}
	if member, ok := strings.CutPrefix(name, "Input."); ok {
		if member == "Text" {
			c.Aliases = []string{"input", "textinput"}
		} else {
			c.Aliases = []string{strings.ToLower(member)}
		}
	}
	for _, arg := range strings.Fields(signature) {
		switch {
		case arg == "style!" || arg == "style?":
			c.StyleIndex = len(c.Params)
			c.StyleRequired = arg == "style!"
		case strings.HasPrefix(arg, "..."):
			c.Variadic = arg[3:]
		default:
			kind, field, annotated := strings.Cut(arg, ":")
			if annotated {
				arg = field
				switch kind {
				case "text":
					c.Text = arg
				case "PressState", "DragState", "DropState":
					c.Child, c.ChildView, c.State = arg, true, kind
				case "child", "view":
					c.Child = arg
					c.ChildView = kind == "view"
				}
			}
			c.Params = append(c.Params, arg)
		}
	}
	return c
}

// Constructors lists Giode's element and compound-component constructors.
// A text, child or view argument can come from inside the tag. A view is
// evaluated when the component requests its content.
var Constructors = []Constructor{
	constructor("Accessible", "child:element fn", "Element", "", ""),
	constructor("AccessibleGroup", "node child:element", "Element", "", ""),
	constructor("Accordion", "style?", "*AccordionElement", "Item SingleOpen", "AnchorContext Context SetExpanded"),
	constructor("AppShell", "config style?", "Element", "", ""),
	constructor("Aside", "width child:content style?", "*AppShellSlot", "", ""),
	constructor("Avatar", "text:name style?", "*AvatarElement", "Image", "AnchorContext Context"),
	constructor("Badge", "text:text style?", "*BadgeElement", "On", "AnchorContext Context"),
	constructor("Box", "style! ...children", "*BoxElement", "Animate Animation OnClick OnHover", "AnchorContext Context"),
	constructor("Button", "text:label style?", "*ButtonElement", "Disabled Icon Label Loading OnClick Styles TrailingIcon Variant", "AnchorContext Click Context Focus"),
	constructor("ByPlatform", "views", "Element", "", ""),
	constructor("CalendarView", "", "*CalendarViewElement", "AgendaDays Header HourHeight Locale Mode Modes OnChange OnCreate OnDayClick OnEventClick OnRange SecondZone SetEvents Snap Source Zone", "Show"),
	constructor("Canvas", "style! draw", "Element", "", ""),
	constructor("Chart", "kind", "*ChartElement", "Animate Categories Description Height Legend OnBrush OnSelect SetGauge SetHeatmap SetSeries Smooth Style Title X Y Y2 Zoomable", "AnchorContext Context ResetZoom"),
	constructor("Chip", "text:label style?", "*ChipElement", "Icon OnClick OnRemove Selected SelectedStyles", "AnchorContext Click Context"),
	constructor("Combobox", "text:placeholder style?", "*ComboboxElement", "Debounce Messages MinChars OnSelect Options Source Strings", "AnchorContext Clear Context SetValue"),
	constructor("CommandPalette", "...commands", "*CommandPaletteElement", "Key Placeholder", "Add Close Open OutOfFlow Run SetCommands SetRecents Toggle"),
	constructor("CopyButton", "text style?", "*CopyButtonElement", "Feedback Labels OnCopy", "AnchorContext Click Context"),
	constructor("DataGrid", "source columns style?", "*DataGridElement", "Checkboxes FilterRow Freeze Label OnActivate OnEdit OnFilter OnLayoutChange OnSelect OnSort RowHeight RowMenu", "AnchorContext ClearFilters Context CopyItems GroupBy MoveColumn Refresh RestoreLayout Select SelectAll SetColumnHidden SetColumns SetFilter SetGroupOpen Sort"),
	constructor("DateCalendar", "style?", "*DateCalendarElement", "Calendar Disabled Limits Locale Months OnMonth OnRange OnSelect Range Zone", "Click Focus SetRange SetSelected ShowMonth"),
	constructor("Dialog", "open view:content style?", "*DialogElement", "AutoFocus Dismissible Label Padding Top", "OutOfFlow"),
	constructor("Divider", "style?", "*DividerElement", "OnHover", "AnchorContext Context Enable RegisterArea"),
	constructor("DocTabs", "style?", "*DocTabsElement", "Add Closable Indicator NoTabMenu OnClose OnCloseTabs OnNew OnPin OnReorder OnSelect TabMenu TabWidth", "AnchorContext Context Insert Move Remove Rename Select SelectNext SetIcon SetModified SetPinned SetTitle SetTooltip"),
	constructor("Draggable", "payload DragState:content", "*DraggableElement", "Content Disabled Export Label LockAxis OnDragEnd OnDragStart Payload Preview Source TouchImmediate", ""),
	constructor("Drawer", "open side width view:content style?", "*DrawerElement", "Animated AutoFocus Dismissible Duration Label Styles SwipeToOpen", "OutOfFlow"),
	constructor("DropListItem", "index child:element", "Element", "", ""),
	constructor("DropTarget", "DropState:content", "*DropTargetElement", "Accept Content Disabled Indicator List OnDrop OnEnter OnLeave", ""),
	constructor("EmojiPicker", "", "*EmojiPickerElement", "OnPick SkinTone", "SetRecents"),
	constructor("Footer", "height child:content style?", "*AppShellSlot", "", ""),
	constructor("Grid", "style! ...children", "*BoxElement", "Animate Animation OnClick OnHover", "AnchorContext Context"),
	constructor("H1", "text:text style?", "Element", "", ""),
	constructor("H2", "text:text style?", "Element", "", ""),
	constructor("H3", "text:text style?", "Element", "", ""),
	constructor("H4", "text:text style?", "Element", "", ""),
	constructor("H5", "text:text style?", "Element", "", ""),
	constructor("H6", "text:text style?", "Element", "", ""),
	constructor("Header", "height child:content style?", "*AppShellSlot", "", ""),
	constructor("Icon", "text:name style?", "Element", "", ""),
	constructor("IconButton", "child:icon style?", "*IconButtonElement", "Icon Label OnClick Styles Variant", "AnchorContext Click Context"),
	constructor("IconIconVG", "data style?", "Element", "", ""),
	constructor("IconImage", "image style?", "Element", "", ""),
	constructor("IconSVG", "text:pathData style?", "Element", "", ""),
	constructor("IconSVGCustom", "pathData viewBox style?", "Element", "", ""),
	constructor("IconSVGEvenOdd", "text:pathData style?", "Element", "", ""),
	constructor("IconSVGStroke", "pathData width style?", "Element", "", ""),
	constructor("Image", "image style?", "*ImageElement", "OnHover", "AnchorContext Context Enable RegisterArea"),
	constructor("Input.AutoComplete", "placeholder options style?", "*AutoCompleteElement", "OnSelect", "AnchorContext Context SetOptions SetText"),
	constructor("Input.Checkbox", "text:label style?", "*CheckboxElement", "Icon OnChange Outlined", "AnchorContext Context SetChecked Toggle"),
	constructor("Input.Color", "text:value style?", "*ColorPickerElement", "Alpha OnChange Presets Styles", "AnchorContext Context SetNRGBA SetValue"),
	constructor("Input.Date", "style?", "*DatePickerElement", "Calendar Disabled Label Limits Locale OnChange Required Zone", "SetValue"),
	constructor("Input.DateRange", "style?", "*DateRangePickerElement", "Labels Limits Locale OnChange", "SetValue"),
	constructor("Input.DateTime", "", "*DateTimeFieldElement", "Labels Locale OnChange Step Zone", "SetValue"),
	constructor("Input.Number", "value style?", "*NumberInputElement", "Decimals Label OnChange Range Step Styles", "AnchorContext Change Context SetValue"),
	constructor("Input.Segmented", "...options", "*SegmentedElement", "Icons OnChange Styles", "AnchorContext Choose Context SetSelected"),
	constructor("Input.Select", "style! ...options", "*SelectElement", "HoverColor ListStyles OnChange Sheet", "AnchorContext Choose Context SetOptions SetSelected"),
	constructor("Input.Slider", "style?", "*SliderElement", "OnChange", "AnchorContext Change Context SetValue"),
	constructor("Input.Switch", "text:label style?", "*SwitchElement", "Disabled KnobColor OnChange", "AnchorContext Context SetChecked Toggle"),
	constructor("Input.Text", "text:placeholder style?", "*InputElement", "Autocorrect Autofill Invalid Keyboard Label Lines MaxLength Multiline OnBlur OnChange OnFocus OnKeys OnPaste Password Placeholder ReadOnly Required SpellCheck SpellLanguage Styles Submit SubmitOn", "AnchorContext Blur ChangeText Context Focus InsertText Redo SelectAll SetCaret SetSelection SetText SubmitText Undo"),
	constructor("Input.Time", "style?", "*TimePickerElement", "Label Locale OnChange Step", "Clear SetValue"),
	constructor("KeyboardInput", "child:content", "*KeyboardInputElement", "Autocorrect Caret Content Keyboard Label OnBlur OnFocus OnKey OnText", "Blur Focus"),
	constructor("LazyList", "count key item style?", "*LazyListElement", "Anchor OnReachEnd OnReachTop StickyHeaders Version", "AnchorContext Context Invalidate ScrollBy ScrollToBottom ScrollToKey"),
	constructor("LicensesView", "data style?", "*LicensesElement", "", ""),
	constructor("Link", "text:text url style?", "RichTextSpan", "WithText", ""),
	constructor("Main", "child:content style?", "Element", "", ""),
	constructor("Markdown", "text:source ...options", "Element", "", ""),
	constructor("Memo", "key view:build ...deps", "Element", "", ""),
	constructor("Mentions", "field", "*MentionsElement", "Format OnPick Trigger TriggerSource", ""),
	constructor("Menu", "style?", "*MenuElement", "CheckItem Clear DisabledColor DisabledItem HoverColor IconItem IconSubMenu Item ItemPadding RadioItem Separator SeparatorColor Shortcut SubMenu", "Close OpenAt OpenAtClick OpenAtWindow OutOfFlow Toggle"),
	constructor("MenuBar", "", "", "OpenOnHover", ""),
	constructor("MultiSelect", "text:placeholder style?", "*MultiSelectElement", "Creatable Max OnChange Options Source Strings", "AnchorContext Context SetValues"),
	constructor("Navbar", "width child:content style?", "*AppShellSlot", "", ""),
	constructor("NewLandmark", "text:name", "*Landmark", "", ""),
	constructor("NewRouter", "...routes", "*Router", "NotFound", "Navigate Push"),
	constructor("NoWindowDrag", "child:element", "Element", "", ""),
	constructor("OnlyOn", "platform view:build", "Element", "", ""),
	constructor("Pagination", "total style?", "*PaginationElement", "OnChange", "AnchorContext Context SetCurrent SetTotal"),
	constructor("Pressable", "PressState:content style?", "*PressableElement", "Content Disabled DragThreshold Focusable Label OnClick OnDoubleClick OnDragEnd OnDragMove OnDragStart OnLongPress OnPress OnPrimaryClick OnSecondaryClick Semantics Styles", "AnchorContext Click Context"),
	constructor("Progress", "value style?", "*ProgressElement", "Label OnHover", "AnchorContext Context Enable RegisterArea"),
	constructor("Raw", "fn", "Element", "", ""),
	constructor("Responsive", "...breakpoints", "Element", "", ""),
	constructor("RichEditor", "text:placeholder style?", "*RichEditorElement", "Clear LoadImage MarkdownShortcuts MinHeight OnChange OnLinkClick OnLinkEdit OnOps OnSubmit PasteMarkdown Placeholder ReadOnly SetDoc SetMarkdown SetText SlashCommands SubmitOn Suggest", "AnchorContext Blur ClearFormatting Context Focus Indent InsertAtom InsertHTML InsertImage InsertMarkdown InsertRule InsertTable InsertText Redo Select SelectAll SetColor SetKind SetLink ToggleMark Undo"),
	constructor("RichText", "style! ...spans", "*RichTextElement", "OnLink Selectable", "AnchorContext Context"),
	constructor("Row", "style! ...children", "*BoxElement", "Animate Animation OnClick OnHover", "AnchorContext Context"),
	constructor("Scroll", "view:content style?", "*ScrollElement", "Anchor Axis FitContent OnReachBottom OnScroll Styles", "AnchorContext Context ScrollBy ScrollTo ScrollToBottom ScrollToDp ScrollToX"),
	constructor("Section", "view:content style?", "Element", "", ""),
	constructor("SelectionArea", "key child:child", "Element", "", ""),
	constructor("Sheet", "open view:content style?", "*SheetElement", "Adaptive AutoFocus Detents Dismissible Footer Styles Title", "OutOfFlow"),
	constructor("SkipLink", "label target style?", "*SkipLinkElement", "", "Click Focus"),
	constructor("Span", "text:text style?", "RichTextSpan", "WithText", ""),
	constructor("SpanElement", "child:element text:text", "RichTextSpan", "WithText", ""),
	constructor("Sparkline", "values style?", "Element", "", ""),
	constructor("Spinner", "style?", "*SpinnerElement", "OnHover", "AnchorContext Context Enable RegisterArea"),
	constructor("SplitPane", "first second", "*SplitPaneElement", "Axis Content DividerColor FirstSize MinSizes OnResize Ratio", ""),
	constructor("Stack", "style! ...children", "*BoxElement", "Animate Animation OnClick OnHover", "AnchorContext Context"),
	constructor("Swipeable", "view:content leading trailing", "*SwipeableElement", "", "AnchorContext Close Context SetActions"),
	constructor("Table", "style! ...rows", "*TableElement", "", "AnchorContext Context"),
	constructor("TableCell", "style! child:content", "*BoxElement", "Animate Animation OnClick OnHover", "AnchorContext Context"),
	constructor("TableHeader", "style! ...cells", "Element", "", ""),
	constructor("TableRow", "style! ...cells", "Element", "", ""),
	constructor("Tabs", "style! ...tabs", "*TabsElement", "Add OnChange", "AnchorContext Context Remove SetLabel SetSelected SetTabs"),
	constructor("Terminal", "", "*TerminalElement", "Attach FontFamily FontSize Label OnBell OnExit OnResize OnTitle Padding Palette", "Blur Clear ClearSelection Focus Paste ScrollBy ScrollToBottom SelectAll Send"),
	constructor("Text", "text:text style?", "*TextElement", "OnHover Selectable", "AnchorContext Context Enable RegisterArea"),
	constructor("TitleBar", "window title style?", "*TitleBarElement", "Hide Icon Leading NativeButtons OnClose Styles Title TitleMaxWidth TitlePlacement Trailing Variant", "AnchorContext Context Press"),
	constructor("TitleBarFlex", "child:element min", "Element", "", ""),
	constructor("Toaster", "style?", "*ToasterElement", "Duration Inset Max Placement Stripe", "Dismiss DismissAll"),
	constructor("Tooltip", "child:trigger content style?", "*TooltipElement", "Placement", "AnchorContext Context SetContent"),
	constructor("Transition", "child:child kind duration easing", "*TransitionElement", "Appear Child Duration Easing Hidden Kind OnDone", "AnchorContext Context Hide SetVisible Show Toggle"),
	constructor("TreeView", "roots draw style?", "*TreeViewElement", "OnActivate OnCollapse OnExpand OnSelect", "AnchorContext Context Expand Focus Reveal Select Toggle"),
	constructor("VirtualList", "count itemHeight item style?", "*VirtualListElement", "ClickFocusesRow OnActivate OnFocusChange OnKey OnReachEnd Overscan", "AnchorContext Context Focus ScrollBy ScrollToIndex SetFocusedIndex"),
	constructor("WindowDragArea", "child:content", "Element", "", ""),
	constructor("Zoomable", "view:content", "*ZoomElement", "DoubleTapScale Limits OnChange WheelZoom", "AnchorContext Context Reset SetScale ZoomIn ZoomOut"),
}

var constructorIndex = func() map[string]int {
	index := make(map[string]int, len(Constructors))
	for i, c := range Constructors {
		index[strings.ToLower(c.Name)] = i
		for _, alias := range c.Aliases {
			index[strings.ToLower(alias)] = i
		}
	}
	return index
}()

// LookupConstructor matches a framework selector, short tag or giode-qualified
// name. Source translation also checks which package a qualifier refers to.
func LookupConstructor(tag string) (Constructor, bool) {
	key := strings.TrimPrefix(strings.ToLower(tag), "giode.")
	i, ok := constructorIndex[key]
	if !ok {
		return Constructor{}, false
	}
	return Constructors[i], true
}
