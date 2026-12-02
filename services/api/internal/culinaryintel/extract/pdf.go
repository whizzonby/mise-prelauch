package extract

import (
	"bytes"
	"compress/zlib"
	"encoding/hex"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"
)

// A small text-PDF reader: objects (including object streams), Flate
// streams, page content streams, Tj/TJ/'/" text operators, line moves, and
// ToUnicode maps for composite fonts. Scanned PDFs (images only) have no text
// layer and are reported as needing OCR, which is not supported. Encrypted
// PDFs are refused. JavaScript, forms and attachments are never read.

type pdfObj struct {
	dict   string
	stream []byte // decoded; nil when none or undecodable
	raw    bool   // stream present but filter unsupported
}

var (
	objRe      = regexp.MustCompile(`(?s)(\d+)\s+(\d+)\s+obj\b(.*?)\bendobj`)
	refRe      = regexp.MustCompile(`(\d+)\s+\d+\s+R`)
	maxPDFObjs = 20000
)

func readPDF(data []byte) (*Document, error) {
	if bytes.Contains(data, []byte("/Encrypt")) {
		return nil, ErrEncrypted
	}
	objs := map[int]*pdfObj{}
	for i, m := range objRe.FindAllSubmatch(data, maxPDFObjs) {
		_ = i
		n, _ := strconv.Atoi(string(m[1]))
		objs[n] = parseObj(m[3])
	}
	// Objects packed in object streams (PDF 1.5+).
	for _, o := range snapshot(objs) {
		if strings.Contains(o.dict, "/ObjStm") && o.stream != nil {
			unpackObjStm(o, objs)
		}
	}
	d := &Document{}
	pages := pageOrder(objs)
	if len(pages) == 0 {
		return nil, ErrCorrupt
	}
	for pi, pn := range pages {
		page := objs[pn]
		fonts := pageFonts(page, objs)
		var content []byte
		for _, cref := range contentRefs(page.dict, objs) {
			if c := objs[cref]; c != nil {
				if c.raw {
					d.Notes = append(d.Notes, fmt.Sprintf("Page %d uses a compression this reader does not support.", pi+1))
				}
				content = append(content, c.stream...)
				content = append(content, '\n')
			}
		}
		lines := textLines(content, fonts)
		for li, l := range lines {
			if strings.TrimSpace(l) != "" {
				d.Blocks = append(d.Blocks, Block{Ref: fmt.Sprintf("page %d line %d", pi+1, li+1), Text: l})
			}
		}
	}
	if len(d.Blocks) == 0 {
		d.Notes = append(d.Notes, "The PDF has no text layer (it may be a scan). Text recognition (OCR) is not supported; upload the Word file or type the recipe.")
	}
	return d, nil
}

func snapshot(m map[int]*pdfObj) []*pdfObj {
	out := make([]*pdfObj, 0, len(m))
	for _, o := range m {
		out = append(out, o)
	}
	return out
}

func parseObj(body []byte) *pdfObj {
	o := &pdfObj{}
	si := bytes.Index(body, []byte("stream"))
	if si < 0 {
		o.dict = string(body)
		return o
	}
	o.dict = string(body[:si])
	rest := body[si+len("stream"):]
	rest = bytes.TrimPrefix(rest, []byte("\r"))
	rest = bytes.TrimPrefix(rest, []byte("\n"))
	end := bytes.LastIndex(rest, []byte("endstream"))
	if end < 0 {
		return o
	}
	raw := bytes.TrimRight(rest[:end], "\r\n")
	switch {
	case strings.Contains(o.dict, "/FlateDecode"):
		zr, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			o.raw = true
			return o
		}
		b, err := io.ReadAll(io.LimitReader(zr, maxPartBytes))
		if err != nil && len(b) == 0 {
			o.raw = true
			return o
		}
		o.stream = b
	case strings.Contains(o.dict, "/Filter"):
		o.raw = true
	default:
		o.stream = raw
	}
	return o
}

func unpackObjStm(o *pdfObj, objs map[int]*pdfObj) {
	n := dictInt(o.dict, "/N")
	first := dictInt(o.dict, "/First")
	if n <= 0 || first <= 0 || first > len(o.stream) {
		return
	}
	head := strings.Fields(string(o.stream[:first]))
	type entry struct{ num, off int }
	var es []entry
	for i := 0; i+1 < len(head) && len(es) < n; i += 2 {
		num, _ := strconv.Atoi(head[i])
		off, _ := strconv.Atoi(head[i+1])
		es = append(es, entry{num, off})
	}
	for i, e := range es {
		start := first + e.off
		end := len(o.stream)
		if i+1 < len(es) {
			end = first + es[i+1].off
		}
		if start < 0 || start > end || end > len(o.stream) {
			continue
		}
		if _, exists := objs[e.num]; !exists {
			objs[e.num] = &pdfObj{dict: string(o.stream[start:end])}
		}
	}
}

func dictInt(dict, key string) int {
	i := strings.Index(dict, key)
	if i < 0 {
		return 0
	}
	f := strings.Fields(dict[i+len(key):])
	if len(f) == 0 {
		return 0
	}
	v, _ := strconv.Atoi(strings.Trim(f[0], "/>]"))
	return v
}

// dictRef returns the object number a key points at ("/Contents 5 0 R").
func dictRef(dict, key string) (int, bool) {
	i := strings.Index(dict, key)
	if i < 0 {
		return 0, false
	}
	m := refRe.FindStringSubmatchIndex(dict[i+len(key):])
	if m == nil || m[0] > 3 {
		return 0, false
	}
	n, _ := strconv.Atoi(dict[i+len(key)+m[2] : i+len(key)+m[3]])
	return n, true
}

// pageOrder walks the page tree from the catalogue; if that fails it falls
// back to every /Type /Page object in file order.
func pageOrder(objs map[int]*pdfObj) []int {
	var root int
	for n, o := range objs {
		if strings.Contains(o.dict, "/Type") && regexp.MustCompile(`/Type\s*/Catalog`).MatchString(o.dict) {
			if r, ok := dictRef(o.dict, "/Pages"); ok {
				root = r
				_ = n
				break
			}
		}
	}
	var out []int
	seen := map[int]bool{}
	var walk func(n, depth int)
	walk = func(n, depth int) {
		o := objs[n]
		if o == nil || seen[n] || depth > 50 || len(out) > 2000 {
			return
		}
		seen[n] = true
		if regexp.MustCompile(`/Type\s*/Page\b`).MatchString(o.dict) && !strings.Contains(o.dict, "/Kids") {
			out = append(out, n)
			return
		}
		i := strings.Index(o.dict, "/Kids")
		if i < 0 {
			return
		}
		j := strings.Index(o.dict[i:], "]")
		if j < 0 {
			return
		}
		for _, m := range refRe.FindAllStringSubmatch(o.dict[i:i+j], -1) {
			k, _ := strconv.Atoi(m[1])
			walk(k, depth+1)
		}
	}
	if root != 0 {
		walk(root, 0)
	}
	if len(out) == 0 {
		pageRe := regexp.MustCompile(`/Type\s*/Page\b`)
		for n := 0; n < 1_000_000 && len(out) < 2000; n++ {
			o, ok := objs[n]
			if !ok {
				if n > len(objs)*4+100 {
					break
				}
				continue
			}
			if pageRe.MatchString(o.dict) {
				out = append(out, n)
			}
		}
	}
	return out
}

func contentRefs(dict string, objs map[int]*pdfObj) []int {
	i := strings.Index(dict, "/Contents")
	if i < 0 {
		return nil
	}
	rest := strings.TrimSpace(dict[i+len("/Contents"):])
	if strings.HasPrefix(rest, "[") {
		j := strings.Index(rest, "]")
		if j < 0 {
			return nil
		}
		var out []int
		for _, m := range refRe.FindAllStringSubmatch(rest[:j], -1) {
			n, _ := strconv.Atoi(m[1])
			out = append(out, n)
		}
		return out
	}
	if n, ok := dictRef(dict, "/Contents"); ok {
		// The reference may itself be an array object.
		if o := objs[n]; o != nil && o.stream == nil && strings.HasPrefix(strings.TrimSpace(o.dict), "[") {
			return contentRefs("/Contents "+o.dict, objs)
		}
		return []int{n}
	}
	return nil
}

// pageFonts maps font resource names (/F1) to their ToUnicode maps.
func pageFonts(page *pdfObj, objs map[int]*pdfObj) map[string]map[string]string {
	out := map[string]map[string]string{}
	res := page.dict
	if n, ok := dictRef(page.dict, "/Resources"); ok && objs[n] != nil {
		res = objs[n].dict
	}
	fi := strings.Index(res, "/Font")
	if fi < 0 {
		return out
	}
	fontDict := res[fi+len("/Font"):]
	if n, ok := dictRef(res, "/Font"); ok && objs[n] != nil {
		fontDict = objs[n].dict
	} else if k := strings.Index(fontDict, ">>"); k >= 0 {
		fontDict = fontDict[:k]
	}
	for _, m := range regexp.MustCompile(`/([A-Za-z0-9_.+-]+)\s+(\d+)\s+\d+\s+R`).FindAllStringSubmatch(fontDict, 200) {
		fn, _ := strconv.Atoi(m[2])
		f := objs[fn]
		if f == nil {
			continue
		}
		if tn, ok := dictRef(f.dict, "/ToUnicode"); ok && objs[tn] != nil && objs[tn].stream != nil {
			out[m[1]] = parseCMap(objs[tn].stream)
		}
	}
	return out
}

func parseCMap(b []byte) map[string]string {
	out := map[string]string{}
	s := string(b)
	hexes := regexp.MustCompile(`<([0-9A-Fa-f]+)>`)
	for _, block := range regexp.MustCompile(`(?s)beginbfchar(.*?)endbfchar`).FindAllStringSubmatch(s, -1) {
		h := hexes.FindAllStringSubmatch(block[1], -1)
		for i := 0; i+1 < len(h); i += 2 {
			out[strings.ToUpper(h[i][1])] = utf16Hex(h[i+1][1])
		}
	}
	for _, block := range regexp.MustCompile(`(?s)beginbfrange(.*?)endbfrange`).FindAllStringSubmatch(s, -1) {
		for _, line := range strings.Split(block[1], "\n") {
			h := hexes.FindAllStringSubmatch(line, -1)
			if len(h) < 3 || strings.Contains(line, "[") {
				continue
			}
			lo, err1 := strconv.ParseUint(h[0][1], 16, 32)
			hi, err2 := strconv.ParseUint(h[1][1], 16, 32)
			dst, err3 := strconv.ParseUint(h[2][1], 16, 32)
			if err1 != nil || err2 != nil || err3 != nil || hi < lo || hi-lo > 5000 {
				continue
			}
			width := len(h[0][1])
			for c := lo; c <= hi; c++ {
				out[fmt.Sprintf("%0*X", width, c)] = string(rune(dst + (c - lo)))
			}
		}
	}
	return out
}

func utf16Hex(h string) string {
	b, err := hex.DecodeString(h)
	if err != nil || len(b)%2 != 0 {
		return ""
	}
	u := make([]uint16, len(b)/2)
	for i := range u {
		u[i] = uint16(b[2*i])<<8 | uint16(b[2*i+1])
	}
	return string(utf16.Decode(u))
}

// textLines runs the text operators of a content stream.
func textLines(content []byte, fonts map[string]map[string]string) []string {
	var lines []string
	var cur strings.Builder
	var cmap map[string]string
	var stack []string
	newline := func() {
		lines = append(lines, strings.TrimSpace(cur.String()))
		cur.Reset()
	}
	show := func(tok string) {
		cur.WriteString(decodeString(tok, cmap))
	}
	toks := tokenize(content)
	for _, t := range toks {
		switch t {
		case "Tf":
			if len(stack) >= 2 {
				cmap = fonts[strings.TrimPrefix(stack[len(stack)-2], "/")]
			}
		case "Tj":
			if len(stack) > 0 {
				show(stack[len(stack)-1])
			}
		case "'", "\"":
			newline()
			if len(stack) > 0 {
				show(stack[len(stack)-1])
			}
		case "TJ":
			if len(stack) > 0 {
				arr := stack[len(stack)-1]
				for _, part := range tokenize([]byte(strings.Trim(arr, "[]"))) {
					if strings.HasPrefix(part, "(") || strings.HasPrefix(part, "<") {
						show(part)
					} else if v, err := strconv.ParseFloat(part, 64); err == nil && v < -200 {
						cur.WriteString(" ") // a wide negative kern is a word gap
					}
				}
			}
		case "Td", "TD", "T*", "Tm", "ET":
			if t == "Td" || t == "TD" {
				// A pure horizontal move stays on the line.
				if len(stack) >= 2 {
					if dy, err := strconv.ParseFloat(stack[len(stack)-1], 64); err == nil && dy == 0 {
						cur.WriteString(" ")
						stack = stack[:0]
						continue
					}
				}
			}
			if cur.Len() > 0 {
				newline()
			}
		}
		if isOperator(t) {
			stack = stack[:0]
		} else {
			stack = append(stack, t)
			if len(stack) > 64 {
				stack = stack[len(stack)-64:]
			}
		}
	}
	if cur.Len() > 0 {
		newline()
	}
	return lines
}

func isOperator(t string) bool {
	if t == "" {
		return false
	}
	c := t[0]
	return (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '\'' || c == '"' || c == '*') && t != "true" && t != "false" && t != "null"
}

// tokenize splits PDF content into strings, hex strings, arrays, names,
// numbers and operators.
func tokenize(b []byte) []string {
	var out []string
	for i := 0; i < len(b); {
		c := b[i]
		switch {
		case c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f' || c == 0:
			i++
		case c == '%':
			for i < len(b) && b[i] != '\n' {
				i++
			}
		case c == '(':
			depth, j := 0, i
			for ; j < len(b); j++ {
				if b[j] == '\\' {
					j++
					continue
				}
				if b[j] == '(' {
					depth++
				} else if b[j] == ')' {
					depth--
					if depth == 0 {
						break
					}
				}
			}
			end := min(j+1, len(b))
			out = append(out, string(b[i:end]))
			i = end
		case c == '<' && i+1 < len(b) && b[i+1] == '<':
			out = append(out, "<<")
			i += 2
		case c == '>' && i+1 < len(b) && b[i+1] == '>':
			out = append(out, ">>")
			i += 2
		case c == '<':
			j := bytes.IndexByte(b[i:], '>')
			if j < 0 {
				return out
			}
			out = append(out, string(b[i:i+j+1]))
			i += j + 1
		case c == '[':
			depth, j := 0, i
			inStr := 0
			for ; j < len(b); j++ {
				switch {
				case b[j] == '\\' && inStr > 0:
					j++
				case b[j] == '(':
					inStr++
				case b[j] == ')' && inStr > 0:
					inStr--
				case b[j] == '[' && inStr == 0:
					depth++
				case b[j] == ']' && inStr == 0:
					depth--
				}
				if depth == 0 {
					break
				}
			}
			end := min(j+1, len(b))
			out = append(out, string(b[i:end]))
			i = end
		default:
			j := i + 1
			for j < len(b) && !bytes.ContainsRune([]byte(" \n\r\t\f()<>[]/%"), rune(b[j])) {
				j++
			}
			out = append(out, string(b[i:j]))
			i = j
		}
	}
	return out
}

// decodeString decodes a literal or hex string with the font's ToUnicode map
// when there is one, else as PDFDocEncoding/Latin-1.
func decodeString(tok string, cmap map[string]string) string {
	var raw []byte
	if strings.HasPrefix(tok, "<") {
		h := strings.Map(func(r rune) rune {
			if strings.ContainsRune("0123456789abcdefABCDEF", r) {
				return r
			}
			return -1
		}, tok)
		if len(h)%2 == 1 {
			h += "0"
		}
		raw, _ = hex.DecodeString(h)
	} else {
		raw = unescape(strings.TrimSuffix(strings.TrimPrefix(tok, "("), ")"))
	}
	if len(cmap) > 0 {
		var b strings.Builder
		width := 2
		for k := range cmap {
			width = len(k) / 2
			break
		}
		for i := 0; i+width <= len(raw); i += width {
			key := strings.ToUpper(hex.EncodeToString(raw[i : i+width]))
			if v, ok := cmap[key]; ok {
				b.WriteString(v)
			}
		}
		return b.String()
	}
	var b strings.Builder
	for _, c := range raw {
		b.WriteRune(rune(c))
	}
	return b.String()
}

func unescape(s string) []byte {
	var out []byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '\\' || i+1 >= len(s) {
			out = append(out, c)
			continue
		}
		i++
		switch s[i] {
		case 'n':
			out = append(out, '\n')
		case 'r':
			out = append(out, '\r')
		case 't':
			out = append(out, '\t')
		case 'b', 'f':
		case '\n':
		case '0', '1', '2', '3', '4', '5', '6', '7':
			j := i
			for j < len(s) && j < i+3 && s[j] >= '0' && s[j] <= '7' {
				j++
			}
			v, _ := strconv.ParseUint(s[i:j], 8, 8)
			out = append(out, byte(v))
			i = j - 1
		default:
			out = append(out, s[i])
		}
	}
	return out
}
