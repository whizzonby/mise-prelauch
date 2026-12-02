package extract

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
)

// ---------------------------------------------------------------- Word

func readDOCX(data []byte) (*Document, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, ErrCorrupt
	}
	body, err := readPart(zr, "word/document.xml")
	if err != nil {
		return nil, err
	}
	styles := map[string]string{}
	if sx, err := readPart(zr, "word/styles.xml"); err == nil {
		styles = styleNames(sx)
	}
	d := &Document{}
	dec := xml.NewDecoder(bytes.NewReader(body))
	dec.Strict = false
	var (
		para       strings.Builder
		style      string
		list       bool
		inText     bool
		paraN      int
		tableDepth int
		tableN     int
		rowN, colN int
		cell       strings.Builder
		cells      []string
	)
	flushPara := func() {
		t := strings.TrimRight(para.String(), " ")
		para.Reset()
		if tableDepth > 0 {
			if cell.Len() > 0 && t != "" {
				cell.WriteString(" ")
			}
			cell.WriteString(t)
			return
		}
		paraN++
		if strings.TrimSpace(t) != "" {
			d.Blocks = append(d.Blocks, Block{Ref: fmt.Sprintf("p%d", paraN), Text: t, Style: style, List: list})
		}
		style, list = "", false
	}
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch e := tok.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "tbl":
				tableDepth++
				if tableDepth == 1 {
					tableN++
					rowN = 0
				}
			case "tr":
				if tableDepth == 1 {
					rowN++
					colN = 0
					cells = cells[:0]
				}
			case "tc":
				if tableDepth == 1 {
					colN++
					cell.Reset()
				}
			case "pStyle":
				if v := attr(e, "val"); v != "" {
					if n, ok := styles[v]; ok {
						style = n
					} else {
						style = v
					}
				}
			case "numPr":
				list = true
			case "t":
				inText = true
			case "tab":
				para.WriteString("\t")
			case "br", "cr":
				para.WriteString(" ")
			case "sym":
				// Symbol-font characters (½ from a symbol font is rare); skip.
			}
		case xml.CharData:
			if inText {
				para.Write(e)
			}
		case xml.EndElement:
			switch e.Name.Local {
			case "t":
				inText = false
			case "p":
				flushPara()
			case "tc":
				if tableDepth == 1 {
					cells = append(cells, strings.TrimSpace(cell.String()))
				}
			case "tr":
				if tableDepth == 1 {
					row := strings.Join(cells, "\t")
					if strings.TrimSpace(row) != "" {
						d.Blocks = append(d.Blocks, Block{Ref: fmt.Sprintf("t%d.r%d", tableN, rowN), Text: row})
					}
				}
			case "tbl":
				tableDepth--
			}
		}
	}
	if len(d.Blocks) == 0 {
		d.Notes = append(d.Notes, "No text was found in the Word document.")
	}
	return d, nil
}

func attr(e xml.StartElement, local string) string {
	for _, a := range e.Attr {
		if a.Name.Local == local {
			return a.Value
		}
	}
	return ""
}

// styleNames maps style ids to their display names ("ListParagraph" → "List Paragraph").
func styleNames(b []byte) map[string]string {
	out := map[string]string{}
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.Strict = false
	cur := ""
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		if e, ok := tok.(xml.StartElement); ok {
			switch e.Name.Local {
			case "style":
				cur = attr(e, "styleId")
			case "name":
				if cur != "" {
					out[cur] = attr(e, "val")
				}
			}
		}
	}
}

// ---------------------------------------------------------------- Excel

func readXLSX(data []byte) (*Document, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, ErrCorrupt
	}
	wb, err := readPart(zr, "xl/workbook.xml")
	if err != nil {
		return nil, err
	}
	rels := map[string]string{}
	if rb, err := readPart(zr, "xl/_rels/workbook.xml.rels"); err == nil {
		var r struct {
			Rel []struct {
				ID     string `xml:"Id,attr"`
				Target string `xml:"Target,attr"`
				Mode   string `xml:"TargetMode,attr"`
			} `xml:"Relationship"`
		}
		_ = xml.Unmarshal(rb, &r)
		for _, x := range r.Rel {
			if x.Mode == "External" {
				continue // never follow external links
			}
			t := x.Target
			if strings.HasPrefix(t, "/") {
				t = strings.TrimPrefix(t, "/")
			} else {
				t = path.Join("xl", t)
			}
			rels[x.ID] = t
		}
	}
	var w struct {
		Sheets []struct {
			Name  string `xml:"name,attr"`
			RID   string `xml:"http://schemas.openxmlformats.org/officeDocument/2006/relationships id,attr"`
			State string `xml:"state,attr"`
		} `xml:"sheets>sheet"`
	}
	if err := xml.Unmarshal(wb, &w); err != nil {
		return nil, ErrCorrupt
	}
	var shared []string
	if sb, err := readPart(zr, "xl/sharedStrings.xml"); err == nil {
		shared = sharedStrings(sb)
	}
	d := &Document{}
	for _, sh := range w.Sheets {
		target := rels[sh.RID]
		if target == "" {
			continue
		}
		sb, err := readPart(zr, target)
		if err != nil {
			d.Notes = append(d.Notes, "Sheet "+sh.Name+" could not be read.")
			continue
		}
		sheet := readSheet(sh.Name, sb, shared)
		if sh.State == "hidden" || sh.State == "veryHidden" {
			d.Notes = append(d.Notes, "Sheet "+sh.Name+" is hidden; it was read but flagged.")
		}
		d.Sheets = append(d.Sheets, sheet)
		for _, row := range sheet.Rows {
			cols := make([]string, 0, len(row.Cells))
			for c := range row.Cells {
				cols = append(cols, c)
			}
			sort.Slice(cols, func(i, j int) bool { return colIndex(cols[i]) < colIndex(cols[j]) })
			parts := make([]string, 0, len(cols))
			for _, c := range cols {
				parts = append(parts, row.Cells[c])
			}
			d.Blocks = append(d.Blocks, Block{Ref: fmt.Sprintf("%s!%d", sh.Name, row.Number), Text: strings.Join(parts, "\t")})
		}
	}
	return d, nil
}

func sharedStrings(b []byte) []string {
	var out []string
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.Strict = false
	var cur strings.Builder
	in, inT, phonetic := false, false, false
	for {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		switch e := tok.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "si":
				in = true
				cur.Reset()
			case "rPh":
				phonetic = true
			case "t":
				inT = true
			}
		case xml.CharData:
			if in && inT && !phonetic {
				cur.Write(e)
			}
		case xml.EndElement:
			switch e.Name.Local {
			case "si":
				out = append(out, cur.String())
				in = false
			case "rPh":
				phonetic = false
			case "t":
				inT = false
			}
		}
	}
}

func readSheet(name string, b []byte, shared []string) Sheet {
	s := Sheet{Name: name}
	dec := xml.NewDecoder(bytes.NewReader(b))
	dec.Strict = false
	var (
		row     *SheetRow
		ref, t  string
		val     strings.Builder
		inV     bool
		inInlT  bool
		hasCell bool
	)
	for {
		tok, err := dec.Token()
		if err != nil {
			return s
		}
		switch e := tok.(type) {
		case xml.StartElement:
			switch e.Name.Local {
			case "row":
				n, _ := strconv.Atoi(attr(e, "r"))
				s.Rows = append(s.Rows, SheetRow{Number: n, Cells: map[string]string{}})
				row = &s.Rows[len(s.Rows)-1]
			case "c":
				ref, t = attr(e, "r"), attr(e, "t")
				val.Reset()
				hasCell = true
			case "v":
				inV = true
			case "t":
				if t == "inlineStr" {
					inInlT = true
				}
			}
		case xml.CharData:
			if inV || inInlT {
				val.Write(e)
			}
		case xml.EndElement:
			switch e.Name.Local {
			case "v":
				inV = false
			case "t":
				inInlT = false
			case "c":
				if row != nil && hasCell {
					v := val.String()
					switch t {
					case "s":
						if i, err := strconv.Atoi(v); err == nil && i >= 0 && i < len(shared) {
							v = shared[i]
						}
					case "b":
						if v == "1" {
							v = "TRUE"
						} else {
							v = "FALSE"
						}
					}
					if strings.TrimSpace(v) != "" {
						row.Cells[letters(ref)] = v
					}
				}
				hasCell = false
			}
		}
	}
}

func letters(ref string) string {
	i := 0
	for i < len(ref) && ref[i] >= 'A' && ref[i] <= 'Z' {
		i++
	}
	return ref[:i]
}

func colIndex(c string) int {
	n := 0
	for _, r := range c {
		n = n*26 + int(r-'A'+1)
	}
	return n
}
