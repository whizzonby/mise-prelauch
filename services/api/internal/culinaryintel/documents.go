package culinaryintel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"

	"mise.tt/api/internal/audit"
	"mise.tt/api/internal/culinaryintel/extract"
	"mise.tt/api/internal/identity"
	"mise.tt/api/internal/platform/db"
	"mise.tt/api/internal/platform/httpx"
)

// DocumentStore keeps original uploads privately, by content hash.
type DocumentStore interface {
	Put(ctx context.Context, sha string, data []byte) error
	Get(ctx context.Context, sha string) ([]byte, error)
	Delete(ctx context.Context, sha string) error
}

// Scanner checks a file for malware. Clean reports true when the file is
// safe; a nil Scanner means none is configured and files stay quarantined
// until an authorized person releases them.
type Scanner interface {
	Name() string
	Scan(ctx context.Context, data []byte) (clean bool, detail string, err error)
}

var shaRe = regexp.MustCompile(`^[0-9a-f]{64}$`)

// FSStore stores files in a private directory as <sha[:2]>/<sha>. The
// directory must not be served by any web server.
type FSStore struct{ Dir string }

func (f FSStore) path(sha string) (string, error) {
	if !shaRe.MatchString(sha) {
		return "", errors.New("culinaryintel: bad document key")
	}
	return filepath.Join(f.Dir, sha[:2], sha), nil
}

func (f FSStore) Put(_ context.Context, sha string, data []byte) error {
	p, err := f.path(sha)
	if err != nil {
		return err
	}
	if _, err := os.Stat(p); err == nil {
		return nil // same content already kept
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (f FSStore) Get(_ context.Context, sha string) ([]byte, error) {
	p, err := f.path(sha)
	if err != nil {
		return nil, err
	}
	fh, err := os.Open(p)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	return io.ReadAll(io.LimitReader(fh, extract.MaxFileBytes+1))
}

func (f FSStore) Delete(_ context.Context, sha string) error {
	p, err := f.path(sha)
	if err != nil {
		return err
	}
	if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Document is an uploaded file's record.
type Document struct {
	ID             string     `json:"id"`
	BatchID        *string    `json:"batch_id"`
	OriginalName   string     `json:"original_name"`
	MediaType      string     `json:"media_type"`
	SizeBytes      int        `json:"size_bytes"`
	SHA256         string     `json:"sha256"`
	Status         string     `json:"status"`
	ScanResult     string     `json:"scan_result"`
	ReleasedAt     *time.Time `json:"released_at"`
	ReleaseReason  string     `json:"release_reason"`
	TextChars      *int       `json:"text_chars"`
	ExtractionNote string     `json:"extraction_note"`
	RetainUntil    string     `json:"retain_until"`
	Purged         bool       `json:"purged"`
	UploadedBy     *string    `json:"uploaded_by"`
	UploaderName   string     `json:"uploader_name"`
	CreatedAt      time.Time  `json:"created_at"`
	// Duplicate: an earlier upload with the same content.
	DuplicateOf *string `json:"duplicate_of"`
	CanDownload bool    `json:"can_download"`
}

const docCols = `d.id, d.batch_id, d.original_name, d.media_type, d.size_bytes, d.sha256, d.status, d.scan_result, d.released_at,
	d.release_reason, d.text_chars, d.extraction_note, d.retain_until::text, d.purged_at IS NOT NULL, d.uploaded_by,
	COALESCE(btrim(u.first_name || ' ' || u.last_name), ''), d.created_at,
	(SELECT x.id FROM recipe_documents x WHERE x.sha256 = d.sha256 AND x.created_at < d.created_at ORDER BY x.created_at LIMIT 1)`

func scanDoc(r pgx.Row) (*Document, error) {
	var d Document
	err := r.Scan(&d.ID, &d.BatchID, &d.OriginalName, &d.MediaType, &d.SizeBytes, &d.SHA256, &d.Status, &d.ScanResult, &d.ReleasedAt,
		&d.ReleaseReason, &d.TextChars, &d.ExtractionNote, &d.RetainUntil, &d.Purged, &d.UploadedBy, &d.UploaderName, &d.CreatedAt, &d.DuplicateOf)
	if err != nil {
		return nil, err
	}
	d.CanDownload = (d.Status == "clean" || d.Status == "released") && !d.Purged
	return &d, nil
}

// cleanName keeps a display name only: letters, digits and a few marks.
func cleanName(n string) string {
	n = filepath.Base(strings.ReplaceAll(n, "\\", "/"))
	n = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), strings.ContainsRune(" ._-()", r):
			return r
		}
		return '_'
	}, n)
	n = strings.TrimSpace(n)
	if n == "" || n == "." {
		n = "document"
	}
	if runes(n) > 200 {
		n = string([]rune(n)[:200])
	}
	return n
}

// storeDocument validates, keeps and records one upload, in quarantine.
func (s *Service) storeDocument(ctx context.Context, tx pgx.Tx, p *identity.Principal, batchID, chefID, name string, data []byte) (string, string, error) {
	if s.Store == nil {
		return "", "", httpx.NewError(503, "uploads_unavailable", "Document uploads are not configured on this server (RECIPE_DOCUMENT_DIR).")
	}
	if len(data) == 0 {
		return "", "", fieldErr("file", "The file is empty.")
	}
	if len(data) > extract.MaxFileBytes {
		return "", "", fieldErr("file", "Files can be up to 10 MB.")
	}
	mt, err := extract.Sniff(data)
	switch {
	case errors.Is(err, extract.ErrMacros):
		return "", "", fieldErr("file", "Files with macros are not accepted. Save the document as a plain .docx or .xlsx.")
	case err != nil:
		return "", "", fieldErr("file", "Upload a Word (.docx), Excel (.xlsx), PDF or plain-text file. The file's content did not match any of these.")
	}
	sum := sha256.Sum256(data)
	sha := hex.EncodeToString(sum[:])
	if err := s.Store.Put(ctx, sha, data); err != nil {
		return "", "", fmt.Errorf("store document: %w", err)
	}
	st, err := s.Settings(ctx)
	if err != nil {
		return "", "", err
	}
	status, result := "quarantined", "No malware scanner is configured: the file is quarantined until an authorized person releases it."
	var scanned *time.Time
	if s.Scanner != nil {
		clean, detail, err := s.Scanner.Scan(ctx, data)
		now := s.Now()
		scanned = &now
		switch {
		case err != nil:
			result = "The scanner could not check the file (" + s.Scanner.Name() + "); it stays quarantined."
		case clean:
			status, result = "clean", "Scanned by "+s.Scanner.Name()+": no threat found."
		default:
			status, result = "rejected", "Rejected by "+s.Scanner.Name()+": "+detail
		}
	}
	retain := s.Now().AddDate(0, 0, st.DocumentRetentionDays)
	var id string
	err = tx.QueryRow(ctx, `INSERT INTO recipe_documents (batch_id, sha256, original_name, media_type, size_bytes, status, scan_result, scanned_at,
		chef_id, uploaded_by, retain_until) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id`,
		nilIfEmpty(batchID), sha, cleanName(name), mt, len(data), status, result, scanned, nilIfEmpty(chefID), p.UserID, retain).Scan(&id)
	if err != nil {
		return "", "", err
	}
	if err := audit.Record(ctx, tx, audit.Entry{ActorUserID: p.UserID, Action: "recipe_document.uploaded", TargetType: "recipe_document", TargetID: id,
		Metadata: map[string]any{"media_type": mt, "size_bytes": len(data), "sha256": sha, "status": status}}); err != nil {
		return "", "", err
	}
	return id, status, nil
}

// Document returns one document's record, if the caller may see it.
func (s *Service) Document(ctx context.Context, p *identity.Principal, id string) (*Document, error) {
	if !uuidRe.MatchString(id) {
		return nil, httpx.ErrNotFound
	}
	d, err := scanDoc(s.pool.QueryRow(ctx, `SELECT `+docCols+` FROM recipe_documents d LEFT JOIN users u ON u.id = d.uploaded_by WHERE d.id = $1`, id))
	if err != nil {
		return nil, notFoundIf(err)
	}
	if !p.Can(identity.PermRecipeIntelRead) && (d.UploadedBy == nil || *d.UploadedBy != p.UserID) {
		return nil, httpx.ErrNotFound
	}
	return d, nil
}

// Download returns the original file of a clean or released document.
func (s *Service) Download(ctx context.Context, p *identity.Principal, id string) (*Document, []byte, error) {
	d, err := s.Document(ctx, p, id)
	if err != nil {
		return nil, nil, err
	}
	if !d.CanDownload {
		if d.Purged {
			return nil, nil, conflict("purged", "The original file was deleted under the retention policy; its extracted text is kept.")
		}
		return nil, nil, conflict("quarantined", "The file is quarantined ("+d.ScanResult+") and cannot be downloaded until it is released.")
	}
	data, err := s.Store.Get(ctx, d.SHA256)
	if err != nil {
		return nil, nil, err
	}
	if err := audit.Record(ctx, s.pool, audit.Entry{ActorUserID: p.UserID, Action: "recipe_document.downloaded", TargetType: "recipe_document", TargetID: id}); err != nil {
		return nil, nil, err
	}
	return d, data, nil
}

// Release lets an authorized person release a quarantined file for download
// (when no scanner is configured). Rejected files are never released.
func (s *Service) Release(ctx context.Context, p *identity.Principal, id, reason string) (*Document, error) {
	reason = strings.TrimSpace(reason)
	if n := runes(reason); n < 5 || n > 300 {
		return nil, fieldErr("reason", "Say why the file is safe to release (for example, the chef sent it from a known address and it opened safely in a viewer).")
	}
	err := db.InTx(ctx, s.pool, func(tx pgx.Tx) error {
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM recipe_documents WHERE id = $1 FOR UPDATE`, id).Scan(&status); err != nil {
			return notFoundIf(err)
		}
		if status != "quarantined" {
			return conflict("not_quarantined", "Only a quarantined file can be released (this one is "+status+").")
		}
		if _, err := tx.Exec(ctx, `UPDATE recipe_documents SET status = 'released', released_by = $2, released_at = now(), release_reason = $3 WHERE id = $1`,
			id, p.UserID, reason); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Entry{ActorUserID: p.UserID, Action: "recipe_document.released", TargetType: "recipe_document", TargetID: id, Reason: reason})
	})
	if err != nil {
		return nil, err
	}
	return s.Document(ctx, p, id)
}

// PurgeExpired deletes original files past their retention date; records and
// extracted text stay (the worker runs it daily).
func (s *Service) PurgeExpired(ctx context.Context) (int, error) {
	rows, err := s.pool.Query(ctx, `SELECT id, sha256 FROM recipe_documents WHERE purged_at IS NULL AND retain_until < $1::date LIMIT 500`, day(s.Now()))
	if err != nil {
		return 0, err
	}
	type doc struct{ id, sha string }
	var list []doc
	for rows.Next() {
		var d doc
		if err := rows.Scan(&d.id, &d.sha); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, d)
	}
	rows.Close()
	n := 0
	for _, d := range list {
		var others int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM recipe_documents WHERE sha256 = $1 AND id <> $2 AND purged_at IS NULL`, d.sha, d.id).Scan(&others); err != nil {
			return n, err
		}
		if others == 0 && s.Store != nil {
			if err := s.Store.Delete(ctx, d.sha); err != nil {
				return n, err
			}
		}
		if _, err := s.pool.Exec(ctx, `UPDATE recipe_documents SET purged_at = now() WHERE id = $1`, d.id); err != nil {
			return n, err
		}
		if err := audit.Record(ctx, s.pool, audit.Entry{Action: "recipe_document.purged", TargetType: "recipe_document", TargetID: d.id}); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

func auditRecord(ctx context.Context, q db.Querier, actor, action, targetType, targetID string, meta map[string]any) error {
	return audit.Record(ctx, q, audit.Entry{ActorUserID: actor, Action: action, TargetType: targetType, TargetID: targetID, Metadata: meta})
}
