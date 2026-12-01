package api

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/imaging"
)

// Files (PRD AST-1..3): uploads stream to a storage location; the row in
// tsuzuri_files is created through the item service (so the caller's
// create permission, folder rules and validation apply), then the
// generated columns — size, checksum, type, dimensions — are set directly,
// since callers can't write them.

// FilesConfig bounds uploads and imports.
type FilesConfig struct {
	MaxUpload          int64 // bytes per file
	ImportAllowPrivate bool  // tests only: let URL imports reach private addresses
	ImportTimeout      time.Duration
	// TransformConcurrency bounds image transforms running at once in this
	// process; 0 means GOMAXPROCS, which follows the container's CPU limit.
	TransformConcurrency int
}

func (a *App) filesConfig() FilesConfig {
	c := a.Files
	if c.MaxUpload == 0 {
		c.MaxUpload = 100 << 20
	}
	if c.ImportTimeout == 0 {
		c.ImportTimeout = 30 * time.Second
	}
	if c.TransformConcurrency <= 0 {
		c.TransformConcurrency = runtime.GOMAXPROCS(0)
	}
	return c
}

// userFileFields are the metadata callers send with an upload.
var userFileFields = []string{"title", "description", "folder", "tags", "location", "filename_download", "focal_point_x", "focal_point_y"}

// stored is what Tsuzuri learned about the bytes.
type stored struct {
	location, key, mime, checksum string
	size                          int64
	width, height                 *int
}

// sniff picks the MIME type from the bytes, then the file name.
func sniff(head []byte, filename string) string {
	t := http.DetectContentType(head)
	if base, _, _ := strings.Cut(t, ";"); base == "application/octet-stream" || base == "text/plain" || base == "text/xml" {
		if byExt := mime.TypeByExtension(strings.ToLower(path.Ext(filename))); byExt != "" {
			t = byExt
		}
	}
	base, _, _ := strings.Cut(t, ";")
	return strings.TrimSpace(base)
}

// mimeAllowed matches patterns like image/* and application/pdf.
func mimeAllowed(list []string, m string) bool {
	if len(list) == 0 {
		return true
	}
	for _, p := range list {
		p = strings.TrimSpace(strings.ToLower(p))
		if p == "*/*" || p == m || (strings.HasSuffix(p, "/*") && strings.HasPrefix(m, strings.TrimSuffix(p, "*"))) {
			return true
		}
	}
	return false
}

func (a *App) allowList(ctx context.Context) ([]string, error) {
	var list []string
	err := a.DB.QueryRow(ctx, `SELECT files_mime_type_allow_list FROM public.tsuzuri_settings`).Scan(&list)
	return list, err
}

// store streams r into the location under key and inspects the result.
func (a *App) store(ctx context.Context, location, key, filename string, r io.Reader) (*stored, error) {
	d, err := a.Storage.Get(location)
	if err != nil {
		return nil, BadRequest("invalid_payload", err.Error(), map[string]any{"field": "storage"})
	}
	limit := a.filesConfig().MaxUpload
	var head bytes.Buffer
	lr := &io.LimitedReader{R: r, N: limit + 1}
	tee := io.TeeReader(lr, &limitedWriter{&head, 512})
	size, sum, err := d.Put(ctx, key, tee)
	if err != nil {
		return nil, err
	}
	if size > limit {
		_ = d.Delete(context.WithoutCancel(ctx), key)
		return nil, &Error{Status: 413, Code: "payload_too_large", Message: fmt.Sprintf("Files are limited to %d MB.", limit>>20)}
	}
	if size == 0 {
		_ = d.Delete(context.WithoutCancel(ctx), key)
		return nil, BadRequest("invalid_payload", "The file is empty.", nil)
	}
	s := &stored{location: location, key: key, mime: sniff(head.Bytes(), filename), checksum: sum, size: size}
	allow, err := a.allowList(ctx)
	if err != nil {
		return nil, err
	}
	if !mimeAllowed(allow, s.mime) {
		_ = d.Delete(context.WithoutCancel(ctx), key)
		return nil, BadRequest("unsupported_media_type", fmt.Sprintf("Files of type %s aren't allowed here.", s.mime), map[string]any{"field": "file"})
	}
	if imaging.Transformable(s.mime) && size <= 64<<20 {
		obj, _, err := d.Open(ctx, key)
		if err == nil {
			buf, _ := io.ReadAll(obj)
			obj.Close()
			if m, err := imaging.Probe(buf); err == nil {
				s.width, s.height = &m.Width, &m.Height
				if m.Type != "" {
					s.mime = m.Type
				}
			}
		}
	}
	return s, nil
}

type limitedWriter struct {
	b *bytes.Buffer
	n int
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	if room := w.n - w.b.Len(); room > 0 {
		w.b.Write(p[:min(room, len(p))])
	}
	return len(p), nil
}

// applyStored writes the generated columns for a file row.
func applyStored(ctx context.Context, tx pgx.Tx, id string, s *stored, user string) error {
	var by any
	if user != "" {
		by = user
	}
	_, err := tx.Exec(ctx, `UPDATE public.tsuzuri_files SET storage = $2, filename_disk = $3, type = $4, filesize = $5, checksum = $6,
		width = $7, height = $8, uploaded_on = clock_timestamp(), modified_on = clock_timestamp(), modified_by = $9, tus_id = NULL, tus_data = NULL
		WHERE id = $1`, id, s.location, s.key, s.mime, s.size, s.checksum, s.width, s.height, by)
	return err
}

func defaultTitle(filename string) string {
	base := strings.TrimSuffix(path.Base(filename), path.Ext(filename))
	base = strings.NewReplacer("_", " ", "-", " ").Replace(base)
	if base == "" || base == "." {
		return ""
	}
	return strings.ToUpper(base[:1]) + base[1:]
}

// createFile stores the bytes and creates the row in one go; on failure the
// bytes are removed again.
func (a *App) createFile(ctx context.Context, c *Caller, meta map[string]any, filename string, body io.Reader) (string, error) {
	id := uuid.NewString()
	location := a.Storage.Default
	if l, ok := meta["storage"].(string); ok && l != "" {
		location = l
	}
	delete(meta, "storage")
	s, err := a.store(ctx, location, id, filename, body)
	if err != nil {
		return "", err
	}
	payload := map[string]any{"id": id}
	for _, k := range userFileFields {
		if v, ok := meta[k]; ok {
			payload[k] = v
		}
	}
	if _, ok := payload["filename_download"]; !ok && filename != "" {
		payload["filename_download"] = path.Base(filename)
	}
	if _, ok := payload["title"]; !ok && filename != "" {
		payload["title"] = defaultTitle(filename)
	}
	if _, ok := payload["folder"]; !ok {
		var folder *string
		if err := a.DB.QueryRow(ctx, `SELECT storage_default_folder::text FROM public.tsuzuri_settings`).Scan(&folder); err == nil && folder != nil {
			payload["folder"] = *folder
		}
	}
	err = pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := a.Items.Create(ctx, tx, c.Writer, c.User(), "tsuzuri_files", payload, nil); err != nil {
			return err
		}
		return applyStored(ctx, tx, id, s, c.User())
	})
	if err != nil {
		if d, derr := a.Storage.Get(location); derr == nil {
			_ = d.Delete(context.WithoutCancel(ctx), id)
		}
		return "", err
	}
	return id, nil
}

// readMultipart walks a multipart body: text parts set metadata for the
// files that follow them (as in the reference CMS), file parts are uploaded.
func (a *App) readMultipart(w http.ResponseWriter, r *http.Request, each func(meta map[string]any, filename string, part io.Reader) error) error {
	mr, err := r.MultipartReader()
	if err != nil {
		return BadRequest("invalid_payload", "Send the file as multipart/form-data.", nil)
	}
	meta := map[string]any{}
	files := 0
	for {
		part, err := mr.NextPart()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return BadRequest("invalid_payload", "The multipart body couldn't be read.", nil)
		}
		if part.FileName() == "" {
			v, err := io.ReadAll(io.LimitReader(part, 64<<10))
			if err != nil {
				return err
			}
			meta[part.FormName()] = string(v)
			continue
		}
		files++
		if err := each(meta, part.FileName(), part); err != nil {
			return err
		}
	}
	if files == 0 {
		return BadRequest("invalid_payload", "Add a file part to the form.", map[string]any{"field": "file"})
	}
	return nil
}

func (a *App) fileRoutes() {
	h := itemsHandler{a}

	fileUpload := func(w http.ResponseWriter, r *http.Request) {
		e, c, ok := h.engine(w, r)
		if !ok {
			return
		}
		var keys []string
		err := a.readMultipart(w, r, func(meta map[string]any, filename string, part io.Reader) error {
			id, err := a.createFile(r.Context(), c, cloneMeta(meta), filename, part)
			if err == nil {
				keys = append(keys, id)
			}
			return err
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		h.respondKeys(w, r, e, c, "tsuzuri_files", keys, len(keys) > 1)
	}
	a.std("POST", "/files", fileUpload)

	a.std("POST", "/files/import", func(w http.ResponseWriter, r *http.Request) {
		e, c, ok := h.engine(w, r)
		if !ok {
			return
		}
		var in struct {
			URL  string         `json:"url"`
			Data map[string]any `json:"data"`
		}
		if err := readJSON(r, &in); err != nil {
			fail(w, r, err)
			return
		}
		u, err := url.Parse(in.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			fail(w, r, BadRequest("invalid_payload", "url must be an http or https address.", map[string]any{"field": "url"}))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), a.filesConfig().ImportTimeout)
		defer cancel()
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
		req.Header.Set("User-Agent", "Tsuzuri file import")
		res, err := a.importClient().Do(req)
		if err != nil {
			msg := "The address couldn't be fetched."
			if errors.Is(err, errBlockedAddress) {
				msg = "That address points to a private network and can't be imported."
			}
			fail(w, r, BadRequest("invalid_payload", msg, map[string]any{"field": "url"}))
			return
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			fail(w, r, BadRequest("invalid_payload", fmt.Sprintf("The address answered %d.", res.StatusCode), map[string]any{"field": "url"}))
			return
		}
		meta := in.Data
		if meta == nil {
			meta = map[string]any{}
		}
		name := path.Base(u.Path)
		if _, params, err := mime.ParseMediaType(res.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
			name = params["filename"]
		}
		id, err := a.createFile(r.Context(), c, meta, name, res.Body)
		if err != nil {
			fail(w, r, err)
			return
		}
		h.respondKeys(w, r, e, c, "tsuzuri_files", []string{id}, false)
	})

	// PATCH /files/{id}: JSON updates metadata; multipart replaces the bytes
	// (keeping the id, so every reference stays valid).
	a.std("PATCH", "/files/{id}", func(w http.ResponseWriter, r *http.Request) {
		ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if ct != "multipart/form-data" {
			bind := r.WithContext(context.WithValue(r.Context(), systemKey{}, "tsuzuri_files"))
			h.Update(w, bind)
			return
		}
		e, c, ok := h.engine(w, r)
		if !ok {
			return
		}
		id := r.PathValue("id")
		var location string
		if err := a.DB.QueryRow(r.Context(), `SELECT storage FROM public.tsuzuri_files WHERE id::text = $1`, id).Scan(&location); err != nil {
			fail(w, r, &Error{Status: 404, Code: "not_found", Message: "file not found"})
			return
		}
		replaced := false
		err := a.readMultipart(w, r, func(meta map[string]any, filename string, part io.Reader) error {
			if replaced {
				return BadRequest("invalid_payload", "Replace one file at a time.", nil)
			}
			replaced = true
			payload := map[string]any{}
			for _, k := range userFileFields {
				if v, ok := meta[k]; ok {
					payload[k] = v
				}
			}
			// Permission first: the caller must be allowed to update this file.
			if err := pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
				return a.Items.Update(r.Context(), tx, c.Writer, c.User(), "tsuzuri_files", id, payload, "", nil)
			}); err != nil {
				return err
			}
			// New bytes go to a fresh key, then the row switches over, so a
			// failed replace never leaves a broken file behind.
			key := uuid.NewString()
			s, err := a.store(r.Context(), location, key, filename, part)
			if err != nil {
				return err
			}
			var old string
			err = pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
				if err := tx.QueryRow(r.Context(), `SELECT filename_disk FROM public.tsuzuri_files WHERE id = $1 FOR UPDATE`, id).Scan(&old); err != nil {
					return err
				}
				if err := applyStored(r.Context(), tx, id, s, c.User()); err != nil {
					return err
				}
				_, err := tx.Exec(r.Context(), `UPDATE public.tsuzuri_files SET filename_download = coalesce($2, filename_download) WHERE id = $1`, id, nullIfEmpty(path.Base(filename)))
				return err
			})
			d, _ := a.Storage.Get(location)
			if err != nil {
				_ = d.Delete(context.WithoutCancel(r.Context()), key)
				return err
			}
			if old != "" && old != key {
				_ = d.Delete(context.WithoutCancel(r.Context()), old)
			}
			a.purgeAssetCache(id)
			return nil
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		h.respondKeys(w, r, e, c, "tsuzuri_files", []string{id}, false)
	})

	// DELETE /files/{id}: the row (permission-checked), then the bytes.
	a.std("DELETE", "/files/{id}", func(w http.ResponseWriter, r *http.Request) {
		_, c, ok := h.engine(w, r)
		if !ok {
			return
		}
		id := r.PathValue("id")
		var location, key string
		err := pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
			if err := tx.QueryRow(r.Context(), `SELECT storage, coalesce(filename_disk, id::text) FROM public.tsuzuri_files WHERE id::text = $1`, id).Scan(&location, &key); err != nil {
				return &Error{Status: 404, Code: "not_found", Message: "file not found"}
			}
			return a.Items.Delete(r.Context(), tx, c.Writer, "tsuzuri_files", id, nil)
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		if d, err := a.Storage.Get(location); err == nil {
			_ = d.Delete(context.WithoutCancel(r.Context()), key)
		}
		a.purgeAssetCache(id)
		WriteOK(w, r, 200, nil)
	})

	a.tusRoutes()
	a.assetRoutes()
}

func cloneMeta(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func nullIfEmpty(s string) any {
	if s == "" || s == "." || s == "/" {
		return nil
	}
	return s
}

// ---------------------------------------------------------------- SSRF guard

var errBlockedAddress = errors.New("blocked address")

// importClient fetches remote files without reaching private networks:
// every connection (including after redirects) is checked against the
// resolved IP, so DNS tricks can't bypass it.
func (a *App) importClient() *http.Client {
	return a.outboundClient(a.filesConfig().ImportAllowPrivate)
}

// outboundClient makes requests to other servers (URL imports, flow
// requests) without reaching private networks unless allowPrivate.
func (a *App) outboundClient(allowPrivate bool) *http.Client {
	dialer := &net.Dialer{Timeout: 10 * time.Second, Control: func(_, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return errBlockedAddress
		}
		if !allowPrivate && !publicIP(ip.Unmap()) {
			return errBlockedAddress
		}
		return nil
	}}
	return &http.Client{
		Transport: &http.Transport{DialContext: dialer.DialContext, Proxy: nil, TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 15 * time.Second},
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 || (req.URL.Scheme != "http" && req.URL.Scheme != "https") {
				return errors.New("too many redirects")
			}
			return nil
		},
	}
}

func publicIP(ip netip.Addr) bool {
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsMulticast() || ip.IsUnspecified() || ip.IsInterfaceLocalMulticast() {
		return false
	}
	for _, p := range []string{"100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "64:ff9b::/96", "2001:db8::/32"} {
		if netip.MustParsePrefix(p).Contains(ip) {
			return false
		}
	}
	return true
}
