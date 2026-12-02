// Package extract turns an uploaded recipe document into plain text blocks,
// each with a reference to where it came from (a paragraph, a sheet cell, a
// PDF page). It reads Word (.docx), Excel (.xlsx), text PDFs and plain text
// with the standard library only.
//
// Documents are untrusted. Nothing here executes content: macros are refused,
// formulas are never evaluated (an .xlsx cell's cached value is read as
// text), external references are ignored, and every read is bounded so a
// small zip cannot expand into gigabytes.
package extract

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"unicode/utf8"
)

// Media types the importer accepts.
const (
	MediaDOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	MediaXLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
	MediaPDF  = "application/pdf"
	MediaText = "text/plain"
)

// Limits.
const (
	MaxFileBytes = 10 << 20 // 10 MB per uploaded file
	maxPartBytes = 25 << 20 // one decompressed zip part
	maxZipFiles  = 2000
	maxBlocks    = 20000
	maxTextChars = 2_000_000
)

// Block is one piece of text and where it came from.
type Block struct {
	// Ref: "p12" (paragraph 12), "t1.r3.c2" (table 1 row 3 cell 2),
	// "Lines!B14" (sheet cell or row "Lines!14"), "page 2 line 7", "line 40".
	Ref   string `json:"ref"`
	Text  string `json:"text"`
	Style string `json:"style,omitempty"`
	// List: a numbered or bulleted paragraph.
	List bool `json:"list,omitempty"`
}

// Sheet is a worksheet as a grid of cached values (xlsx only).
type Sheet struct {
	Name string     `json:"name"`
	Rows []SheetRow `json:"rows"`
}

// SheetRow is one row; Cells are keyed by column letters.
type SheetRow struct {
	Number int               `json:"number"`
	Cells  map[string]string `json:"cells"`
}

// Document is the extracted content.
type Document struct {
	MediaType string  `json:"media_type"`
	Blocks    []Block `json:"blocks"`
	Sheets    []Sheet `json:"sheets,omitempty"`
	// Notes: anything the reader skipped or could not read.
	Notes []string `json:"notes,omitempty"`
}

// Text joins the blocks, one per line.
func (d *Document) Text() string {
	var b strings.Builder
	for _, bl := range d.Blocks {
		b.WriteString(bl.Text)
		b.WriteByte('\n')
	}
	return b.String()
}

// Errors.
var (
	ErrTooLarge    = errors.New("extract: file is larger than 10 MB")
	ErrUnsupported = errors.New("extract: unsupported file type (Word .docx, Excel .xlsx, PDF or plain text)")
	ErrMacros      = errors.New("extract: the file contains macros, which are not accepted")
	ErrCorrupt     = errors.New("extract: the file could not be read")
	ErrEncrypted   = errors.New("extract: the file is encrypted")
)

// Sniff decides the media type from the content, never from the file name
// or the client's Content-Type. It returns ErrUnsupported or ErrMacros.
func Sniff(data []byte) (string, error) {
	if len(data) == 0 {
		return "", ErrUnsupported
	}
	if len(data) > MaxFileBytes {
		return "", ErrTooLarge
	}
	switch {
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return MediaPDF, nil
	case bytes.HasPrefix(data, []byte("PK\x03\x04")):
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return "", ErrCorrupt
		}
		if len(zr.File) > maxZipFiles {
			return "", ErrCorrupt
		}
		ct, err := readPart(zr, "[Content_Types].xml")
		if err != nil {
			return "", ErrUnsupported
		}
		for _, f := range zr.File {
			n := strings.ToLower(f.Name)
			if strings.HasSuffix(n, "vbaproject.bin") || strings.Contains(n, "/activex/") {
				return "", ErrMacros
			}
		}
		s := string(ct)
		switch {
		case strings.Contains(s, "macroEnabled"):
			return "", ErrMacros
		case strings.Contains(s, "wordprocessingml.document.main+xml"):
			return MediaDOCX, nil
		case strings.Contains(s, "spreadsheetml.sheet.main+xml"):
			return MediaXLSX, nil
		}
		return "", ErrUnsupported
	case bytes.HasPrefix(data, []byte{0xD0, 0xCF, 0x11, 0xE0}):
		// Legacy .doc/.xls (OLE2), or an encrypted OOXML package.
		return "", ErrUnsupported
	}
	if utf8.Valid(data) && !bytes.ContainsRune(data, 0) && strings.HasPrefix(http.DetectContentType(data), "text/plain") {
		return MediaText, nil
	}
	return "", ErrUnsupported
}

// Read extracts a document of the given (sniffed) media type.
func Read(mediaType string, data []byte) (*Document, error) {
	if len(data) > MaxFileBytes {
		return nil, ErrTooLarge
	}
	var (
		d   *Document
		err error
	)
	switch mediaType {
	case MediaDOCX:
		d, err = readDOCX(data)
	case MediaXLSX:
		d, err = readXLSX(data)
	case MediaPDF:
		d, err = readPDF(data)
	case MediaText:
		d = readText(data)
	default:
		return nil, ErrUnsupported
	}
	if err != nil {
		return nil, err
	}
	d.MediaType = mediaType
	total := 0
	for i := range d.Blocks {
		total += len(d.Blocks[i].Text)
		if total > maxTextChars || i >= maxBlocks {
			d.Blocks = d.Blocks[:i]
			d.Notes = append(d.Notes, "The document is very long; only the first part was read.")
			break
		}
	}
	return d, nil
}

func readText(data []byte) *Document {
	d := &Document{}
	for i, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		if t := strings.TrimRight(line, " \t\r"); strings.TrimSpace(t) != "" {
			d.Blocks = append(d.Blocks, Block{Ref: fmt.Sprintf("line %d", i+1), Text: t})
		}
	}
	return d
}

// readPart reads a zip member, bounded.
func readPart(zr *zip.Reader, name string) ([]byte, error) {
	for _, f := range zr.File {
		if f.Name == name {
			if f.UncompressedSize64 > maxPartBytes {
				return nil, ErrTooLarge
			}
			rc, err := f.Open()
			if err != nil {
				return nil, ErrCorrupt
			}
			defer rc.Close()
			b, err := io.ReadAll(io.LimitReader(rc, maxPartBytes+1))
			if err != nil {
				return nil, ErrCorrupt
			}
			if len(b) > maxPartBytes {
				return nil, ErrTooLarge
			}
			return b, nil
		}
	}
	return nil, fmt.Errorf("extract: %s missing: %w", name, ErrCorrupt)
}
