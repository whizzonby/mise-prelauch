package extract

import (
	"archive/zip"
	"bytes"
	"compress/zlib"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestSniffAndReadFixtures(t *testing.T) {
	for name, want := range map[string]string{"../testdata/mise-recipes.docx": MediaDOCX, "../testdata/mise-subscription-cost-plan.xlsx": MediaXLSX} {
		b, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		mt, err := Sniff(b)
		if err != nil || mt != want {
			t.Fatalf("%s: %q %v", name, mt, err)
		}
		d, err := Read(mt, b)
		if err != nil || len(d.Blocks) == 0 {
			t.Fatalf("%s: %v (%d blocks)", name, err, len(d.Blocks))
		}
	}
	b, _ := os.ReadFile("../testdata/mise-recipes.docx")
	d, _ := Read(MediaDOCX, b)
	if d.Blocks[0].Text != "Baked Baigan Pie" || d.Blocks[0].Ref != "p1" {
		t.Errorf("first block = %+v", d.Blocks[0])
	}
	// Formulas are never evaluated: the xlsx reader returns cached values.
	b, _ = os.ReadFile("../testdata/mise-subscription-cost-plan.xlsx")
	x, _ := Read(MediaXLSX, b)
	var plans *Sheet
	for i := range x.Sheets {
		if x.Sheets[i].Name == "Plans" {
			plans = &x.Sheets[i]
		}
	}
	if plans == nil {
		t.Fatal("no Plans sheet")
	}
	for _, r := range plans.Rows {
		if r.Number == 11 && !strings.HasPrefix(r.Cells["B"], "118.726921") {
			t.Errorf("Plans!B11 = %q (cached value expected)", r.Cells["B"])
		}
	}
}

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, c := range files {
		w, _ := zw.Create(n)
		w.Write([]byte(c))
	}
	zw.Close()
	return buf.Bytes()
}

func TestMacrosAndUnknownFilesAreRefused(t *testing.T) {
	docm := zipOf(t, map[string]string{
		"[Content_Types].xml": `<Types><Override ContentType="application/vnd.ms-word.document.macroEnabled.main+xml"/></Types>`,
		"word/document.xml":   "<w:document/>", "word/vbaProject.bin": "x"})
	if _, err := Sniff(docm); err != ErrMacros {
		t.Errorf("docm: %v", err)
	}
	disguised := zipOf(t, map[string]string{
		"[Content_Types].xml": `<Types><Override ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>`,
		"word/document.xml":   "<w:document/>", "word/vbaProject.bin": "x"})
	if _, err := Sniff(disguised); err != ErrMacros {
		t.Errorf("docx with a macro part: %v", err)
	}
	for _, b := range [][]byte{{0x4d, 0x5a, 0x90, 0x00}, {0xD0, 0xCF, 0x11, 0xE0, 1, 2}, []byte("\x89PNG\r\n\x1a\n....")} {
		if _, err := Sniff(b); err == nil {
			t.Errorf("% x accepted", b[:4])
		}
	}
	if mt, err := Sniff([]byte("Callaloo Soup\n2 cups callaloo\n")); err != nil || mt != MediaText {
		t.Errorf("text: %q %v", mt, err)
	}
	if _, err := Sniff(make([]byte, MaxFileBytes+1)); err != ErrTooLarge {
		t.Errorf("large: %v", err)
	}
}

// pdfWith builds a minimal one-page PDF around a content stream.
func pdfWith(content []byte, flate bool) []byte {
	stream, filter := content, ""
	if flate {
		var b bytes.Buffer
		zw := zlib.NewWriter(&b)
		zw.Write(content)
		zw.Close()
		stream, filter = b.Bytes(), "/Filter /FlateDecode "
	}
	var p bytes.Buffer
	p.WriteString("%PDF-1.4\n")
	p.WriteString("1 0 obj << /Type /Catalog /Pages 2 0 R >> endobj\n")
	p.WriteString("2 0 obj << /Type /Pages /Kids [3 0 R] /Count 1 >> endobj\n")
	p.WriteString("3 0 obj << /Type /Page /Parent 2 0 R /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >> endobj\n")
	fmt.Fprintf(&p, "4 0 obj << %s/Length %d >>\nstream\n", filter, len(stream))
	p.Write(stream)
	p.WriteString("\nendstream\nendobj\n")
	p.WriteString("5 0 obj << /Type /Font /Subtype /Type1 /BaseFont /Helvetica >> endobj\n")
	p.WriteString("trailer << /Root 1 0 R >>\n%%EOF\n")
	return p.Bytes()
}

func TestPDFTextLayer(t *testing.T) {
	content := []byte("BT /F1 12 Tf 72 720 Td (Callaloo Soup) Tj 0 -14 Td (2 cups Callaloo bush) Tj 0 -14 Td [(Method) -50 (:)] TJ T* (Simmer \\(covered\\) for 20 minutes.) Tj ET")
	for _, flate := range []bool{false, true} {
		b := pdfWith(content, flate)
		mt, err := Sniff(b)
		if err != nil || mt != MediaPDF {
			t.Fatalf("sniff %v", err)
		}
		d, err := Read(mt, b)
		if err != nil {
			t.Fatal(err)
		}
		got := []string{}
		for _, bl := range d.Blocks {
			got = append(got, bl.Text)
		}
		want := []string{"Callaloo Soup", "2 cups Callaloo bush", "Method:", "Simmer (covered) for 20 minutes."}
		if strings.Join(got, "|") != strings.Join(want, "|") {
			t.Errorf("flate=%v: %q", flate, got)
		}
		if d.Blocks[1].Ref != "page 1 line 2" {
			t.Errorf("ref %q", d.Blocks[1].Ref)
		}
	}
	scan := pdfWith([]byte("q 100 0 0 100 0 0 cm /Im1 Do Q"), true)
	d, err := Read(MediaPDF, scan)
	if err != nil || len(d.Blocks) != 0 || len(d.Notes) == 0 || !strings.Contains(d.Notes[0], "OCR") {
		t.Errorf("scanned PDF: %v %+v", err, d)
	}
	if _, err := Read(MediaPDF, []byte("%PDF-1.4\n1 0 obj << /Encrypt 2 0 R >> endobj")); err != ErrEncrypted {
		t.Errorf("encrypted: %v", err)
	}
}
