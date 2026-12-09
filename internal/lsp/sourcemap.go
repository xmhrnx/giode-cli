package lsp

import (
	"regexp"
	"strconv"
	"strings"
)

// sourceMap relates positions in Go generated from a .gox file to the
// .gox file, through the generated file's line directives: a
// "//line f.gox:N" line puts the next line at line N, and a
// "/*line f.gox:L:C*/" comment puts what follows it at line L, column C.
// Lines and columns here count from 0 and columns are bytes.
type sourceMap struct {
	gen, src *text
	// segs holds, for each generated line, where its stretches of code
	// come from, in order of column.
	segs [][]segment
	// bySrc indexes the segments by the source line they start on.
	bySrc map[int][]segRef
}

// segment is a stretch of a generated line whose code follows on from
// one place in the source.
type segment struct {
	genCol, srcLine, srcCol int
}

type segRef struct {
	genLine, seg int
}

var (
	lineDirective  = regexp.MustCompile(`^//line ([^:]+):(\d+)$`)
	blockDirective = regexp.MustCompile(`^/\*line ([^:*]+):(\d+):(\d+)\*/`)
)

// newSourceMap reads the directives in gen that name file (a base name).
func newSourceMap(gen, src *text, file string) *sourceMap {
	m := &sourceMap{gen: gen, src: src, segs: make([][]segment, len(gen.lines)), bySrc: map[int][]segRef{}}
	valid := false
	srcLine, srcCol := 0, 0 // of the generated line's start, when valid
	for l := range gen.lines {
		start, end := gen.lines[l], gen.lineEnd(l)
		line := gen.s[start:end]
		if sub := lineDirective.FindStringSubmatch(strings.TrimRight(line, "\r")); sub != nil && sub[1] == file {
			n, _ := strconv.Atoi(sub[2])
			valid, srcLine, srcCol = true, n-1, 0
			continue
		}
		if valid {
			m.add(l, segment{0, srcLine, srcCol})
		}
		// Block directives on the line.
		for i := 0; i < len(line); {
			j := strings.Index(line[i:], "/*line ")
			if j < 0 {
				break
			}
			i += j
			sub := blockDirective.FindStringSubmatch(line[i:])
			if sub == nil || sub[1] != file {
				i += len("/*line ")
				continue
			}
			ln, _ := strconv.Atoi(sub[2])
			col, _ := strconv.Atoi(sub[3])
			i += len(sub[0])
			m.add(l, segment{i, ln - 1, col - 1})
			valid = true
		}
		// The next line continues the last stretch.
		if n := len(m.segs[l]); n > 0 {
			srcLine, srcCol = m.segs[l][n-1].srcLine+1, 0
		}
	}
	return m
}

func (m *sourceMap) add(genLine int, s segment) {
	m.segs[genLine] = append(m.segs[genLine], s)
	m.bySrc[s.srcLine] = append(m.bySrc[s.srcLine], segRef{genLine, len(m.segs[genLine]) - 1})
}

// toSource returns the source offset of generated offset i, and false
// when i is in the header, before any directive.
func (m *sourceMap) toSource(i int) (int, bool) {
	l, c := m.gen.lineCol(i)
	segs := m.segs[l]
	k := -1
	for j, s := range segs {
		if s.genCol <= c {
			k = j
		}
	}
	if k < 0 {
		return 0, false
	}
	s := segs[k]
	return m.src.at(s.srcLine, s.srcCol+c-s.genCol), true
}

// toGen returns the generated offset of source offset i, and false when
// no generated code comes from its line. Of the stretches that cover i,
// it prefers one whose code is the same as the source's there, then the
// one starting closest to i.
func (m *sourceMap) toGen(i int) (int, bool) {
	l, c := m.src.lineCol(i)
	best, bestScore := -1, -1
	for _, r := range m.bySrc[l] {
		s := m.segs[r.genLine][r.seg]
		if s.srcCol > c {
			continue
		}
		end := m.gen.lineEnd(r.genLine) - m.gen.lines[r.genLine]
		if r.seg+1 < len(m.segs[r.genLine]) {
			end = m.segs[r.genLine][r.seg+1].genCol
		}
		gc := s.genCol + c - s.srcCol
		if gc > end {
			continue
		}
		g := m.gen.lines[r.genLine] + gc
		score := s.srcCol // nearer starts score higher
		if same(m.src.s, i, m.gen.s, g) {
			score += 1 << 20
		}
		if score > bestScore {
			best, bestScore = g, score
		}
	}
	return best, best >= 0
}

// same reports whether a and b hold the same code around offsets i and j:
// the identifier or character before and at them.
func same(a string, i int, b string, j int) bool {
	lo := 0
	for i-lo > 0 && j-lo > 0 && lo < 32 && isWordByte(a[i-lo-1]) {
		lo++
	}
	hi := 0
	for i+hi < len(a) && j+hi < len(b) && hi < 32 && isWordByte(a[i+hi]) {
		hi++
	}
	if lo == 0 && hi == 0 {
		// Punctuation: compare the character itself.
		return i < len(a) && j < len(b) && a[i] == b[j]
	}
	if j-lo < 0 || j+hi > len(b) {
		return false
	}
	return a[i-lo:i+hi] == b[j-lo:j+hi]
}

func isWordByte(c byte) bool {
	return c == '_' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}
