// Package installer makes Windows setup programs with NSIS.
package installer

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"text/template"

	_ "image/jpeg"

	"golang.org/x/image/draw"

	"github.com/xmhrnx/giode-cli/internal/progress"
)

// Options describe the app to install.
type Options struct {
	// Name is the display name; ID the app ID, which keys the
	// uninstall entry.
	Name, ID string
	// Version is major.minor.patch, Publisher and Website what Windows'
	// list of installed apps shows.
	Version, Publisher, Website string
	// Exe is the built program; Icon a PNG for the setup program's icon
	// (optional); License a text file to accept (optional).
	Exe, Icon, License string
	// Files are installed next to the program: the DLLs it loads.
	Files []string
	// FileTypes are registered for Explorer's "Open with", and removed
	// on uninstall.
	FileTypes []FileType
	// PerMachine installs for every user, asking for administrator
	// rights; otherwise for the current user without asking.
	PerMachine bool
	// DesktopShortcut adds a desktop shortcut.
	DesktopShortcut bool
	// ContextMenu are Explorer context menu entries to register, and
	// remove on uninstall.
	ContextMenu []Verb
	// Firewall adds an inbound Windows Firewall rule allowing the app on
	// private and domain networks (FirewallPublic adds public ones), so
	// devices on the network reach it without Windows' first-run prompt,
	// and removes it on uninstall. A per-user installer asks for
	// administrator rights for this step alone; declining skips the rule.
	Firewall, FirewallPublic bool
	// StartMenu adds a Start menu shortcut. ChooseShortcuts lets the
	// user choose the shortcuts on a page of their own, ticked as
	// StartMenu and DesktopShortcut say.
	StartMenu, ChooseShortcuts bool
	// RunAfterInstall offers to start the app on the finish page.
	RunAfterInstall bool
	// Pages are the pages in order (see PageNames); empty shows the
	// usual ones (DefaultPages).
	Pages []string
	// WelcomeImage (164x314, down the left of the welcome and finish
	// pages) and HeaderImage (150x57, at the top right of the others)
	// are PNG or JPEG pictures, scaled and cropped to fit. InstallerIcon
	// replaces Icon as the setup program's icon.
	WelcomeImage, HeaderImage, InstallerIcon string
	// WelcomeTitle, WelcomeText, FinishTitle and FinishText replace the
	// welcome and finish pages' texts.
	WelcomeTitle, WelcomeText, FinishTitle, FinishText string
	// CustomPages are pages of the app's own.
	CustomPages []Page
	// Choices are checkboxes on the options page; their states go to
	// installer-options.json in the install folder, as
	// {"id": true, ...}.
	Choices []Choice
	// Script is a template of the setup script to use instead of the
	// built-in one (see Template), with the same data.
	Script string
	// Output is the setup program to write.
	Output string
	// Verbose prints the makensis command and its output.
	Verbose bool
}

// FileType is a file type the app opens: its ProgID (a class of its
// own, "com.example.player.mkv"), description, extensions with the dot
// and an optional icon (.ico).
type FileType struct {
	ProgID, Name string
	Extensions   []string
	Icon         string
}

// Page is a custom page: a title, a subtitle, text, and an optional
// picture above the text (a PNG or JPEG).
type Page struct {
	ID, Title, Subtitle, Text, Image string
}

// Choice is a checkbox on the options page.
type Choice struct {
	ID, Label string
	Default   bool
}

// PageNames are the built-in pages.
var PageNames = []string{"welcome", "license", "shortcuts", "directory", "options", "install", "finish"}

// DefaultPages are the pages shown when Options.Pages is empty: the
// welcome page, the custom pages, then the license, shortcuts,
// directory and options pages when there's something for them, the
// installation and the finish page.
func DefaultPages(o Options) []string {
	pages := []string{"welcome"}
	for _, p := range o.CustomPages {
		pages = append(pages, p.ID)
	}
	if o.License != "" {
		pages = append(pages, "license")
	}
	if o.ChooseShortcuts {
		pages = append(pages, "shortcuts")
	}
	pages = append(pages, "directory")
	if len(o.Choices) > 0 {
		pages = append(pages, "options")
	}
	return append(pages, "install", "finish")
}

// Verb is an Explorer context menu entry: a key under
// Software\Classes (*\shell\name, Directory\shell\name, ...), its
// label, and the giode context action and path argument (%1, %V) its
// command passes to the app.
type Verb struct {
	Key, Label, ID, Arg string
	// CLSID, when set, makes it a DropTarget verb for that COM class,
	// served by the app (the giode library registers it): Explorer
	// hands the whole selection to one launch instead of starting the
	// app once per item.
	CLSID string
}

// Build writes a setup program with makensis: a wizard (welcome,
// license, folder, progress, finish with "Run"), Start menu and optional
// desktop shortcuts, an entry in Settings > Apps with an uninstaller,
// and per-user or per-machine install.
func Build(o Options) error {
	makensis, err := findMakensis()
	if err != nil {
		return err
	}
	work, err := os.MkdirTemp("", "giode-nsis-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)
	d := newScriptData(o)
	d.Exe, d.Output = abs(o.Exe), abs(o.Output)
	if icon := cmpOr(o.InstallerIcon, o.Icon); icon != "" {
		d.IconFile = filepath.Join(work, "app.ico")
		if err := writeICO(icon, d.IconFile); err != nil {
			return fmt.Errorf("installer icon: %w", err)
		}
	}
	if o.License != "" {
		d.License = abs(o.License)
	}
	if o.WelcomeImage != "" {
		d.WelcomeBMP = filepath.Join(work, "welcome.bmp")
		if _, err := writeBMP(o.WelcomeImage, d.WelcomeBMP, 164, 314, true); err != nil {
			return fmt.Errorf("welcome image: %w", err)
		}
	}
	if o.HeaderImage != "" {
		d.HeaderBMP = filepath.Join(work, "header.bmp")
		if _, err := writeBMP(o.HeaderImage, d.HeaderBMP, 150, 57, true); err != nil {
			return fmt.Errorf("header image: %w", err)
		}
	}
	for i := range d.Custom {
		p := &d.Custom[i]
		if p.Image == "" {
			continue
		}
		p.BMP = filepath.Join(work, fmt.Sprintf("page%d.bmp", i))
		size, err := writeBMP(p.Image, p.BMP, customImageW, customImageH, false)
		if err != nil {
			return fmt.Errorf("page %s's image: %w", p.ID, err)
		}
		p.BMPWidth, p.BMPHeight = size.X, size.Y
	}
	for _, f := range append([]string{o.Exe}, o.Files...) {
		if st, err := os.Stat(f); err == nil {
			d.SizeKB += (st.Size() + 1023) / 1024
		}
	}
	tmpl := nsisTemplate
	if o.Script != "" {
		src, err := os.ReadFile(o.Script)
		if err != nil {
			return fmt.Errorf("installer script: %w", err)
		}
		if tmpl, err = template.New(filepath.Base(o.Script)).Funcs(templateFuncs).Parse(string(src)); err != nil {
			return fmt.Errorf("installer script: %w", err)
		}
	}
	var script bytes.Buffer
	if err := tmpl.Execute(&script, d); err != nil {
		return fmt.Errorf("installer script: %w", err)
	}
	nsi := filepath.Join(work, "setup.nsi")
	if err := os.WriteFile(nsi, script.Bytes(), 0o644); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(d.Output), 0o755); err != nil {
		return err
	}
	cmd := exec.Command(makensis, "-V2", "-INPUTCHARSET", "UTF8", nsi)
	if o.Verbose {
		fmt.Fprintln(os.Stderr, "+", strings.Join(cmd.Args, " "))
	}
	done := progress.Command(cmd)
	out, err := cmd.CombinedOutput()
	done(err)
	if o.Verbose {
		os.Stderr.Write(out)
	}
	if err != nil {
		return fmt.Errorf("makensis: %w\n%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Script returns the NSIS script Build would compile, for tests and
// for customizing.
func Script(o Options) (string, error) {
	d := newScriptData(o)
	d.IconFile, d.License = cmpOr(o.InstallerIcon, o.Icon), o.License
	d.WelcomeBMP, d.HeaderBMP = o.WelcomeImage, o.HeaderImage
	for i := range d.Custom {
		if d.Custom[i].Image != "" {
			d.Custom[i].BMP, d.Custom[i].BMPWidth, d.Custom[i].BMPHeight = d.Custom[i].Image, customImageW, customImageH
		}
	}
	var b bytes.Buffer
	err := nsisTemplate.Execute(&b, d)
	return b.String(), err
}

// Template is the built-in setup script, a Go text/template: the
// starting point for Options.Script. q quotes a string for NSIS, base
// takes a path's file name, escaped, and text quotes text with its line
// breaks.
func Template() string { return nsisSource }

// newScriptData is d for o, but for the files Build prepares.
func newScriptData(o Options) scriptData {
	d := scriptData{Options: o, ExeName: filepath.Base(o.Exe), Exe: o.Exe, Output: o.Output}
	d.PageList = o.Pages
	if len(d.PageList) == 0 {
		d.PageList = DefaultPages(o)
	}
	for _, p := range o.CustomPages {
		d.Custom = append(d.Custom, customPage{Page: p})
	}
	return d
}

// customImageW and customImageH bound a custom page's picture, in
// pixels at 100% scaling: the page's width, and room for text below.
const customImageW, customImageH = 440, 120

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func abs(p string) string {
	a, err := filepath.Abs(p)
	if err != nil {
		return p
	}
	return a
}

// findMakensis finds NSIS's compiler on the PATH or in its Windows
// install folder.
func findMakensis() (string, error) {
	if p, err := exec.LookPath("makensis"); err == nil {
		return p, nil
	}
	if runtime.GOOS == "windows" {
		for _, root := range []string{os.Getenv("ProgramFiles(x86)"), os.Getenv("ProgramFiles")} {
			p := filepath.Join(root, "NSIS", "makensis.exe")
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
	}
	return "", errors.New("building a Windows installer needs NSIS: winget install NSIS.NSIS, brew install makensis, or apt install nsis")
}

// writeICO converts a PNG to a Windows icon with the usual sizes, each
// stored as PNG (supported since Windows Vista).
func writeICO(src, dst string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	img, _, err := image.Decode(f)
	f.Close()
	if err != nil {
		return err
	}
	sizes := []int{16, 24, 32, 48, 64, 128, 256}
	var images [][]byte
	for _, s := range sizes {
		dstImg := image.NewNRGBA(image.Rect(0, 0, s, s))
		draw.CatmullRom.Scale(dstImg, dstImg.Bounds(), img, img.Bounds(), draw.Src, nil)
		var b bytes.Buffer
		if err := png.Encode(&b, dstImg); err != nil {
			return err
		}
		images = append(images, b.Bytes())
	}
	var out bytes.Buffer
	binary.Write(&out, binary.LittleEndian, [3]uint16{0, 1, uint16(len(sizes))})
	offset := 6 + 16*len(sizes)
	for i, s := range sizes {
		dim := uint8(s)
		if s >= 256 {
			dim = 0 // 0 means 256
		}
		binary.Write(&out, binary.LittleEndian, struct {
			W, H, Colors, Reserved uint8
			Planes, BitCount       uint16
			Size, Offset           uint32
		}{dim, dim, 0, 0, 1, 32, uint32(len(images[i])), uint32(offset)})
		offset += len(images[i])
	}
	for _, b := range images {
		out.Write(b)
	}
	return os.WriteFile(dst, out.Bytes(), 0o644)
}

type scriptData struct {
	Options
	ExeName, Exe, Output, IconFile, License string
	SizeKB                                  int64
	// WelcomeBMP and HeaderBMP are the pictures as BMP files.
	WelcomeBMP, HeaderBMP string
	// PageList are the pages to show, in order; Custom the custom pages.
	PageList []string
	Custom   []customPage
}

// customPage is a custom page with its picture as a BMP file.
type customPage struct {
	Page
	BMP                 string
	BMPWidth, BMPHeight int
}

// CustomIndex returns the index of the custom page with id, or -1, for
// the template.
func (d scriptData) CustomIndex(id string) int {
	for i := range d.Custom {
		if d.Custom[i].ID == id {
			return i
		}
	}
	return -1
}

// templateFuncs are the setup script template's functions.
var templateFuncs = template.FuncMap{
	"q": func(s string) string {
		s = strings.ReplaceAll(s, "$", "$$")
		s = strings.ReplaceAll(s, `"`, `$\"`)
		return `"` + s + `"`
	},
	// base is a file's name, escaped for inside a quoted string.
	"base": func(s string) string {
		s = filepath.Base(s)
		s = strings.ReplaceAll(s, "$", "$$")
		return strings.ReplaceAll(s, `"`, `$\"`)
	},
	// text quotes multi-line text, its line breaks as NSIS's.
	"text": func(s string) string {
		s = strings.ReplaceAll(s, "$", "$$")
		s = strings.ReplaceAll(s, `"`, `$\"`)
		s = strings.ReplaceAll(s, "\r\n", "\n")
		return `"` + strings.ReplaceAll(s, "\n", `$\r$\n`) + `"`
	},
	"inc":   func(i int) int { return i + 1 },
	"mul18": func(i int) int { return i * 18 },
}

// nsisTemplate is the setup script. NSIS strings are quoted with
// double quotes; the q function escapes them.
var nsisTemplate = template.Must(template.New("nsis").Funcs(templateFuncs).Parse(nsisSource))

const nsisSource = `Unicode true
ManifestDPIAware true
SetCompressor /SOLID lzma
!include "MUI2.nsh"
!include "x64.nsh"
!include "LogicLib.nsh"
!include "nsDialogs.nsh"
!include "FileFunc.nsh"

!define APPNAME {{q .Name}}
!define APPID {{q .ID}}
!define EXE {{q .ExeName}}
!define UNINST_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\${APPID}"
{{- if .Firewall}}
!define FW_DELETE 'advfirewall firewall delete rule name="${APPNAME}" dir=in'
!define FW_ADD 'advfirewall firewall add rule name="${APPNAME}" dir=in action=allow enable=yes profile={{if .FirewallPublic}}any{{else}}private,domain{{end}} program="$INSTDIR\${EXE}"'
{{- end}}

Name "${APPNAME}"
OutFile {{q .Output}}
BrandingText "${APPNAME} {{.Version}}"
{{- if .PerMachine}}
RequestExecutionLevel admin
InstallDir "$PROGRAMFILES64\${APPNAME}"
!define REGROOT HKLM
{{- else}}
RequestExecutionLevel user
InstallDir "$LOCALAPPDATA\Programs\${APPNAME}"
!define REGROOT HKCU
{{- end}}
InstallDirRegKey ${REGROOT} "${UNINST_KEY}" "InstallLocation"

VIProductVersion "{{.Version}}.0"
VIAddVersionKey "ProductName" "${APPNAME}"
VIAddVersionKey "ProductVersion" "{{.Version}}"
VIAddVersionKey "FileVersion" "{{.Version}}"
VIAddVersionKey "CompanyName" {{q .Publisher}}
VIAddVersionKey "FileDescription" "${APPNAME} Setup"
VIAddVersionKey "LegalCopyright" {{q .Publisher}}

{{- if .IconFile}}
!define MUI_ICON {{q .IconFile}}
!define MUI_UNICON {{q .IconFile}}
{{- end}}
{{- if .WelcomeBMP}}
!define MUI_WELCOMEFINISHPAGE_BITMAP {{q .WelcomeBMP}}
!define MUI_UNWELCOMEFINISHPAGE_BITMAP {{q .WelcomeBMP}}
{{- end}}
{{- if .HeaderBMP}}
!define MUI_HEADERIMAGE
!define MUI_HEADERIMAGE_RIGHT
!define MUI_HEADERIMAGE_BITMAP {{q .HeaderBMP}}
!define MUI_HEADERIMAGE_UNBITMAP {{q .HeaderBMP}}
{{- end}}
!define MUI_ABORTWARNING

; Whether to make the shortcuts, and the options' states: set in
; .onInit, changed on their pages.
Var StartMenuShortcut
Var DesktopShortcut
{{- range $i, $c := .Choices}}
Var Choice{{$i}}
Var ChoiceBox{{$i}}
{{- end}}
Var StartMenuBox
Var DesktopBox
Var PageImage

{{- $d := .}}
{{- range .PageList}}
{{- if eq . "welcome"}}
{{- if $d.WelcomeTitle}}
!define MUI_WELCOMEPAGE_TITLE {{text $d.WelcomeTitle}}
{{- end}}
{{- if $d.WelcomeText}}
!define MUI_WELCOMEPAGE_TEXT {{text $d.WelcomeText}}
{{- end}}
!insertmacro MUI_PAGE_WELCOME
{{- else if eq . "license"}}{{if $d.License}}
!insertmacro MUI_PAGE_LICENSE {{q $d.License}}
{{- end}}
{{- else if eq . "shortcuts"}}
Page custom ShortcutsPage ShortcutsLeave
{{- else if eq . "directory"}}
!insertmacro MUI_PAGE_DIRECTORY
{{- else if eq . "options"}}{{if $d.Choices}}
Page custom OptionsPage OptionsLeave
{{- end}}
{{- else if eq . "install"}}
!insertmacro MUI_PAGE_INSTFILES
{{- else if eq . "finish"}}
{{- if $d.RunAfterInstall}}
!define MUI_FINISHPAGE_RUN "$INSTDIR\${EXE}"
{{- end}}
{{- if $d.FinishTitle}}
!define MUI_FINISHPAGE_TITLE {{text $d.FinishTitle}}
{{- end}}
{{- if $d.FinishText}}
!define MUI_FINISHPAGE_TEXT {{text $d.FinishText}}
{{- end}}
!insertmacro MUI_PAGE_FINISH
{{- else}}{{$i := $d.CustomIndex .}}{{if ge $i 0}}
Page custom CustomPage{{$i}}
{{- end}}
{{- end}}
{{- end}}
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"
{{- range $i, $p := .Custom}}

Function CustomPage{{$i}}
	!insertmacro MUI_HEADER_TEXT {{text $p.Title}} {{text $p.Subtitle}}
	nsDialogs::Create 1018
	Pop $0
	${If} $0 == error
		Abort
	${EndIf}
{{- if $p.BMP}}
	InitPluginsDir
	File "/oname=$PLUGINSDIR\page{{$i}}.bmp" {{q $p.BMP}}
	${NSD_CreateBitmap} 0 0 {{$p.BMPWidth}}px {{$p.BMPHeight}}px ""
	Pop $1
	${NSD_SetImage} $1 "$PLUGINSDIR\page{{$i}}.bmp" $PageImage
	${NSD_CreateLabel} 0 {{inc $p.BMPHeight}}px 100% -{{inc $p.BMPHeight}}px {{text $p.Text}}
{{- else}}
	${NSD_CreateLabel} 0 0 100% 100% {{text $p.Text}}
{{- end}}
	Pop $1
	nsDialogs::Show
{{- if $p.BMP}}
	${NSD_FreeImage} $PageImage
{{- end}}
FunctionEnd
{{- end}}

Function ShortcutsPage
	!insertmacro MUI_HEADER_TEXT "Shortcuts" "Choose where to find ${APPNAME}."
	nsDialogs::Create 1018
	Pop $0
	${If} $0 == error
		Abort
	${EndIf}
	${NSD_CreateCheckbox} 0 0 100% 12u "Add a shortcut to the Start menu"
	Pop $StartMenuBox
	${NSD_SetState} $StartMenuBox $StartMenuShortcut
	${NSD_CreateCheckbox} 0 18u 100% 12u "Add a shortcut to the desktop"
	Pop $DesktopBox
	${NSD_SetState} $DesktopBox $DesktopShortcut
	nsDialogs::Show
FunctionEnd

Function ShortcutsLeave
	${NSD_GetState} $StartMenuBox $StartMenuShortcut
	${NSD_GetState} $DesktopBox $DesktopShortcut
FunctionEnd
{{- if .Choices}}

Function OptionsPage
	!insertmacro MUI_HEADER_TEXT "Options" "Choose how ${APPNAME} is set up."
	nsDialogs::Create 1018
	Pop $0
	${If} $0 == error
		Abort
	${EndIf}
{{- range $i, $c := .Choices}}
	${NSD_CreateCheckbox} 0 {{mul18 $i}}u 100% 12u {{q $c.Label}}
	Pop $ChoiceBox{{$i}}
	${NSD_SetState} $ChoiceBox{{$i}} $Choice{{$i}}
{{- end}}
	nsDialogs::Show
FunctionEnd

Function OptionsLeave
{{- range $i, $c := .Choices}}
	${NSD_GetState} $ChoiceBox{{$i}} $Choice{{$i}}
{{- end}}
FunctionEnd
{{- end}}

Function .onInit
	StrCpy $StartMenuShortcut {{if .StartMenu}}${BST_CHECKED}{{else}}${BST_UNCHECKED}{{end}}
	StrCpy $DesktopShortcut {{if .DesktopShortcut}}${BST_CHECKED}{{else}}${BST_UNCHECKED}{{end}}
{{- range $i, $c := .Choices}}
	StrCpy $Choice{{$i}} {{if $c.Default}}${BST_CHECKED}{{else}}${BST_UNCHECKED}{{end}}
{{- end}}
	; Choices made elsewhere - the app's own setup window runs this one
	; silently with them: /STARTMENU=0|1 /DESKTOP=0|1 /CHOICE<n>=0|1.
	${GetParameters} $R0
	ClearErrors
	${GetOptions} $R0 "/STARTMENU=" $R1
	${IfNot} ${Errors}
		StrCpy $StartMenuShortcut $R1
	${EndIf}
	ClearErrors
	${GetOptions} $R0 "/DESKTOP=" $R1
	${IfNot} ${Errors}
		StrCpy $DesktopShortcut $R1
	${EndIf}
{{- range $i, $c := .Choices}}
	ClearErrors
	${GetOptions} $R0 "/CHOICE{{$i}}=" $R1
	${IfNot} ${Errors}
		StrCpy $Choice{{$i}} $R1
	${EndIf}
{{- end}}
{{- if .PerMachine}}
	${If} ${RunningX64}
		SetRegView 64
	${EndIf}
	SetShellVarContext all
{{- else}}
	SetShellVarContext current
{{- end}}
FunctionEnd

Function un.onInit
{{- if .PerMachine}}
	${If} ${RunningX64}
		SetRegView 64
	${EndIf}
	SetShellVarContext all
{{- else}}
	SetShellVarContext current
{{- end}}
FunctionEnd

Section "Install"
	SetOutPath "$INSTDIR"
	File {{q .Exe}}
{{- range .Files}}
	File {{q .}}
{{- end}}
{{- range .FileTypes}}{{if .Icon}}
	File {{q .Icon}}
{{- end}}{{end}}
	WriteUninstaller "$INSTDIR\Uninstall.exe"
	${If} $StartMenuShortcut == ${BST_CHECKED}
		CreateShortCut "$SMPROGRAMS\${APPNAME}.lnk" "$INSTDIR\${EXE}"
	${EndIf}
	${If} $DesktopShortcut == ${BST_CHECKED}
		CreateShortCut "$DESKTOP\${APPNAME}.lnk" "$INSTDIR\${EXE}"
	${EndIf}
{{- if .Choices}}
	; The options' states, for the app to read.
	FileOpen $9 "$INSTDIR\installer-options.json" w
	FileWrite $9 "{"
{{- range $i, $c := .Choices}}
	FileWrite $9 '{{if $i}},{{end}}"{{$c.ID}}":'
	${If} $Choice{{$i}} == ${BST_CHECKED}
		FileWrite $9 "true"
	${Else}
		FileWrite $9 "false"
	${EndIf}
{{- end}}
	FileWrite $9 "}"
	FileClose $9
{{- end}}
	WriteRegStr ${REGROOT} "${UNINST_KEY}" "DisplayName" "${APPNAME}"
	WriteRegStr ${REGROOT} "${UNINST_KEY}" "DisplayVersion" "{{.Version}}"
	WriteRegStr ${REGROOT} "${UNINST_KEY}" "Publisher" {{q .Publisher}}
{{- if .Website}}
	WriteRegStr ${REGROOT} "${UNINST_KEY}" "URLInfoAbout" {{q .Website}}
{{- end}}
	WriteRegStr ${REGROOT} "${UNINST_KEY}" "DisplayIcon" "$INSTDIR\${EXE}"
	WriteRegStr ${REGROOT} "${UNINST_KEY}" "InstallLocation" "$INSTDIR"
	WriteRegStr ${REGROOT} "${UNINST_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
	WriteRegStr ${REGROOT} "${UNINST_KEY}" "QuietUninstallString" '"$INSTDIR\Uninstall.exe" /S'
	WriteRegDWORD ${REGROOT} "${UNINST_KEY}" "NoModify" 1
	WriteRegDWORD ${REGROOT} "${UNINST_KEY}" "NoRepair" 1
	WriteRegDWORD ${REGROOT} "${UNINST_KEY}" "EstimatedSize" {{.SizeKB}}
{{- range .FileTypes}}
	WriteRegStr ${REGROOT} {{q (printf "Software\\Classes\\%s" .ProgID)}} "" {{q .Name}}
	WriteRegStr ${REGROOT} {{q (printf "Software\\Classes\\%s\\DefaultIcon" .ProgID)}} "" {{if .Icon}}"$INSTDIR\{{base .Icon}}"{{else}}"$INSTDIR\${EXE},0"{{end}}
	WriteRegStr ${REGROOT} {{q (printf "Software\\Classes\\%s\\shell\\open\\command" .ProgID)}} "" '"$INSTDIR\${EXE}" "%1"'
{{- $id := .ProgID}}
{{- range .Extensions}}
	WriteRegStr ${REGROOT} {{q (printf "Software\\Classes\\%s\\OpenWithProgids" .)}} {{q $id}} ""
	WriteRegStr ${REGROOT} "Software\Classes\Applications\${EXE}\SupportedTypes" {{q .}} ""
{{- end}}
{{- end}}
{{- if .FileTypes}}
	System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, p 0, p 0)'
{{- end}}
{{- if .Firewall}}
	; An inbound firewall rule, replacing one an earlier install added.
{{- if .PerMachine}}
	nsExec::Exec 'netsh ${FW_DELETE}'
	Pop $0
	nsExec::Exec 'netsh ${FW_ADD}'
	Pop $0
{{- else}}
	ExecShellWait "runas" "netsh" '${FW_DELETE}' SW_HIDE
	ExecShellWait "runas" "netsh" '${FW_ADD}' SW_HIDE
{{- end}}
{{- end}}
{{- range .ContextMenu}}
	WriteRegStr ${REGROOT} {{q (printf "Software\\Classes\\%s" .Key)}} "MUIVerb" {{q .Label}}
	WriteRegStr ${REGROOT} {{q (printf "Software\\Classes\\%s" .Key)}} "Icon" "$INSTDIR\${EXE}"
	WriteRegStr ${REGROOT} {{q (printf "Software\\Classes\\%s\\command" .Key)}} "" '"$INSTDIR\${EXE}" --giode-action={{.ID}} "{{.Arg}}"'
{{- if .CLSID}}
	WriteRegStr ${REGROOT} {{q (printf "Software\\Classes\\%s" .Key)}} "MultiSelectModel" "Player"
	WriteRegStr ${REGROOT} {{q (printf "Software\\Classes\\%s\\DropTarget" .Key)}} "CLSID" {{q .CLSID}}
	WriteRegStr ${REGROOT} {{q (printf "Software\\Classes\\CLSID\\%s\\LocalServer32" .CLSID)}} "" '"$INSTDIR\${EXE}"'
{{- end}}
{{- end}}
SectionEnd

Section "Uninstall"
{{- if .Firewall}}
{{- if .PerMachine}}
	nsExec::Exec 'netsh ${FW_DELETE}'
	Pop $0
{{- else}}
	ExecShellWait "runas" "netsh" '${FW_DELETE}' SW_HIDE
{{- end}}
{{- end}}
	Delete "$INSTDIR\${EXE}"
{{- range .Files}}
	Delete "$INSTDIR\{{base .}}"
{{- end}}
	Delete "$INSTDIR\Uninstall.exe"
	Delete "$INSTDIR\installer-options.json"
{{- range .FileTypes}}
	DeleteRegKey ${REGROOT} {{q (printf "Software\\Classes\\%s" .ProgID)}}
{{- $id := .ProgID}}
{{- range .Extensions}}
	DeleteRegValue ${REGROOT} {{q (printf "Software\\Classes\\%s\\OpenWithProgids" .)}} {{q $id}}
{{- end}}
{{- if .Icon}}
	Delete "$INSTDIR\{{base .Icon}}"
{{- end}}
{{- end}}
{{- if .FileTypes}}
	DeleteRegKey ${REGROOT} "Software\Classes\Applications\${EXE}"
{{- end}}
	RMDir "$INSTDIR"
	Delete "$SMPROGRAMS\${APPNAME}.lnk"
	Delete "$DESKTOP\${APPNAME}.lnk"
	DeleteRegKey ${REGROOT} "${UNINST_KEY}"
{{- range .ContextMenu}}
	DeleteRegKey ${REGROOT} {{q (printf "Software\\Classes\\%s" .Key)}}
{{- if .CLSID}}
	DeleteRegKey ${REGROOT} {{q (printf "Software\\Classes\\CLSID\\%s" .CLSID)}}
{{- end}}
{{- end}}
SectionEnd
`
