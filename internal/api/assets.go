package api

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/go-fuego/fuego"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"tsuzuri/internal/imaging"
	"tsuzuri/internal/query"
	"tsuzuri/internal/storage"
)

// ---------------------------------------------------------------- tus

// tus 1.0 resumable uploads (core, creation, termination) at /files/tus.
// The row exists from the start with tus_id set (so it's hidden from
// /assets); chunks append to a staging file; the last chunk moves the bytes
// to storage and fills in the generated columns.

const tusVersion = "1.0.0"

func tusHeaders(w http.ResponseWriter, max int64) {
	w.Header().Set("Tus-Resumable", tusVersion)
	w.Header().Set("Tus-Version", tusVersion)
	w.Header().Set("Tus-Extension", "creation,termination")
	w.Header().Set("Tus-Max-Size", strconv.FormatInt(max, 10))
	w.Header().Set("Cache-Control", "no-store")
}

func parseTusMetadata(h string) map[string]string {
	out := map[string]string{}
	for _, pair := range strings.Split(h, ",") {
		k, v, _ := strings.Cut(strings.TrimSpace(pair), " ")
		if k == "" {
			continue
		}
		b, err := base64.StdEncoding.DecodeString(v)
		if err == nil {
			out[k] = string(b)
		}
	}
	return out
}

func (a *App) staging() (*os.Root, error) {
	dir := a.StagingDir
	if dir == "" {
		dir = os.TempDir()
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenRoot(dir)
}

type tusUpload struct {
	id, user, filename, location string
	length                       int64
}

func (a *App) tusLoad(ctx context.Context, id string) (*tusUpload, error) {
	u := &tusUpload{id: id}
	var data []byte
	var by *string
	err := a.DB.QueryRow(ctx, `SELECT uploaded_by::text, tus_data, storage FROM public.tsuzuri_files WHERE id::text = $1 AND tus_id IS NOT NULL`, id).Scan(&by, &data, &u.location)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, &Error{Status: 404, Code: "not_found", Message: "upload not found"}
	}
	if err != nil {
		return nil, err
	}
	var d struct {
		Length   int64  `json:"length"`
		Filename string `json:"filename"`
	}
	_ = json.Unmarshal(data, &d)
	u.length, u.filename = d.Length, d.Filename
	if by != nil {
		u.user = *by
	}
	return u, nil
}

func (a *App) tusRoutes() {
	h := itemsHandler{a}
	max := a.filesConfig().MaxUpload
	fuego.OptionsStd(a.server.F, BasePath+"/files/tus", func(w http.ResponseWriter, r *http.Request) {
		tusHeaders(w, max)
		w.WriteHeader(http.StatusNoContent)
	}, fuego.OptionHide())

	a.std("POST", "/files/tus", func(w http.ResponseWriter, r *http.Request) {
		_, c, ok := h.engine(w, r)
		if !ok {
			return
		}
		tusHeaders(w, max)
		length, err := strconv.ParseInt(r.Header.Get("Upload-Length"), 10, 64)
		if err != nil || length <= 0 {
			fail(w, r, BadRequest("invalid_payload", "Upload-Length must be a positive size.", nil))
			return
		}
		if length > max {
			fail(w, r, &Error{Status: 413, Code: "payload_too_large", Message: fmt.Sprintf("Files are limited to %d MB.", max>>20)})
			return
		}
		meta := parseTusMetadata(r.Header.Get("Upload-Metadata"))
		filename := meta["filename"]
		payload := map[string]any{}
		id := uuid.NewString()
		payload["id"] = id
		for _, k := range []string{"title", "folder", "description"} {
			if v := meta[k]; v != "" {
				payload[k] = v
			}
		}
		if _, ok := payload["title"]; !ok && filename != "" {
			payload["title"] = defaultTitle(filename)
		}
		if filename != "" {
			payload["filename_download"] = path.Base(filename)
		}
		location := a.Storage.Default
		if l := meta["storage"]; l != "" {
			if _, err := a.Storage.Get(l); err != nil {
				fail(w, r, BadRequest("invalid_payload", err.Error(), nil))
				return
			}
			location = l
		}
		root, err := a.staging()
		if err != nil {
			fail(w, r, err)
			return
		}
		defer root.Close()
		data, _ := json.Marshal(map[string]any{"length": length, "filename": filename})
		err = pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error {
			if _, err := a.Items.Create(r.Context(), tx, c.Writer, c.User(), "tsuzuri_files", payload, nil); err != nil {
				return err
			}
			_, err := tx.Exec(r.Context(), `UPDATE public.tsuzuri_files SET tus_id = $1, tus_data = $2, storage = $3, filesize = $4 WHERE id::text = $1`, id, data, location, length)
			return err
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		f, err := root.OpenFile(id, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			fail(w, r, err)
			return
		}
		f.Close()
		w.Header().Set("Location", BasePath+"/files/tus/"+id)
		w.WriteHeader(http.StatusCreated)
	})

	// Only the uploader (or an admin) may continue or cancel an upload.
	owner := func(w http.ResponseWriter, r *http.Request) (*tusUpload, *Caller, bool) {
		c := callerOf(r)
		u, err := a.tusLoad(r.Context(), r.PathValue("id"))
		if err == nil && c.User() != u.user && !c.Perms.Admin() {
			err = &Error{Status: 404, Code: "not_found", Message: "upload not found"}
		}
		if err != nil {
			tusHeaders(w, max)
			fail(w, r, err)
			return nil, nil, false
		}
		return u, c, true
	}

	// Go's mux answers HEAD with GET routes; tus clients use HEAD.
	a.std("GET", "/files/tus/{id}", func(w http.ResponseWriter, r *http.Request) {
		u, _, ok := owner(w, r)
		if !ok {
			return
		}
		root, err := a.staging()
		if err != nil {
			fail(w, r, err)
			return
		}
		defer root.Close()
		st, err := root.Stat(u.id)
		if err != nil {
			fail(w, r, &Error{Status: 404, Code: "not_found", Message: "upload not found"})
			return
		}
		tusHeaders(w, max)
		w.Header().Set("Upload-Offset", strconv.FormatInt(st.Size(), 10))
		w.Header().Set("Upload-Length", strconv.FormatInt(u.length, 10))
		w.WriteHeader(http.StatusOK)
	})

	a.std("PATCH", "/files/tus/{id}", func(w http.ResponseWriter, r *http.Request) {
		u, c, ok := owner(w, r)
		if !ok {
			return
		}
		tusHeaders(w, max)
		if r.Header.Get("Content-Type") != "application/offset+octet-stream" {
			fail(w, r, &Error{Status: 415, Code: "unsupported_media_type", Message: "Send chunks as application/offset+octet-stream."})
			return
		}
		root, err := a.staging()
		if err != nil {
			fail(w, r, err)
			return
		}
		defer root.Close()
		f, err := root.OpenFile(u.id, os.O_WRONLY|os.O_APPEND, 0o600)
		if err != nil {
			fail(w, r, &Error{Status: 404, Code: "not_found", Message: "upload not found"})
			return
		}
		st, _ := f.Stat()
		offset, err := strconv.ParseInt(r.Header.Get("Upload-Offset"), 10, 64)
		if err != nil || offset != st.Size() {
			f.Close()
			fail(w, r, &Error{Status: 409, Code: "conflict", Message: "Upload-Offset doesn't match the upload."})
			return
		}
		n, err := io.Copy(f, io.LimitReader(r.Body, u.length-offset))
		f.Close()
		if err != nil && n == 0 {
			fail(w, r, err)
			return
		}
		now := offset + n
		w.Header().Set("Upload-Offset", strconv.FormatInt(now, 10))
		if now < u.length {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// Complete: move the bytes into storage.
		src, err := root.Open(u.id)
		if err != nil {
			fail(w, r, err)
			return
		}
		s, err := a.store(r.Context(), u.location, u.id, u.filename, src)
		src.Close()
		if err != nil {
			fail(w, r, err)
			return
		}
		if err := pgx.BeginFunc(r.Context(), a.DB, func(tx pgx.Tx) error { return applyStored(r.Context(), tx, u.id, s, c.User()) }); err != nil {
			fail(w, r, err)
			return
		}
		_ = root.Remove(u.id)
		w.WriteHeader(http.StatusNoContent)
	})

	a.std("DELETE", "/files/tus/{id}", func(w http.ResponseWriter, r *http.Request) {
		u, _, ok := owner(w, r)
		if !ok {
			return
		}
		if _, err := a.DB.Exec(r.Context(), `DELETE FROM public.tsuzuri_files WHERE id::text = $1 AND tus_id IS NOT NULL`, u.id); err != nil {
			fail(w, r, err)
			return
		}
		if root, err := a.staging(); err == nil {
			_ = root.Remove(u.id)
			root.Close()
		}
		tusHeaders(w, max)
		w.WriteHeader(http.StatusNoContent)
	})
}

// ---------------------------------------------------------------- assets

// GET /assets/{id}[/{filename}] (PRD AST-4..6) serves the original bytes
// (never a redirect to the bucket) with range and ETag support, or a
// libvips transform. Access needs read permission on the file row; the
// transform policy comes from settings (all, presets or none).

type preset struct {
	Key                string `json:"key"`
	Fit                string `json:"fit"`
	Width              int    `json:"width"`
	Height             int    `json:"height"`
	Quality            int    `json:"quality"`
	Format             string `json:"format"`
	WithoutEnlargement *bool  `json:"withoutEnlargement"`
}

// risky types are downloaded, never rendered on our origin.
var risky = map[string]bool{"text/html": true, "image/svg+xml": true, "application/xhtml+xml": true, "text/xml": true,
	"application/xml": true, "application/javascript": true, "text/javascript": true}

// transformSlots bounds concurrent transforms. libvips memory lives outside
// the Go heap, so this is what keeps a burst of transforms inside the
// container's memory limit. It used to follow runtime.NumCPU, the node's
// cores: 32 transforms at once in a 0.5 CPU, 512 MiB pod.
func (a *App) transformSlots() chan struct{} {
	a.slotsOnce.Do(func() { a.slots = make(chan struct{}, a.filesConfig().TransformConcurrency) })
	return a.slots
}

type fileRow struct {
	ID, Storage, Key, Type, Filename, Checksum string
	FocalX, FocalY                             *int
	Modified                                   time.Time
}

func (a *App) assetRoutes() {
	serve := func(w http.ResponseWriter, r *http.Request) {
		c := callerOf(r)
		id := r.PathValue("id")
		if _, err := uuid.Parse(id); err != nil {
			writeError(w, r, &Error{Status: 404, Code: "not_found", Message: "file not found"})
			return
		}
		e, err := a.Engine(r.Context())
		if err != nil {
			fail(w, r, err)
			return
		}
		// Access: the caller must be able to read this file's row.
		q, _ := query.Parse(url.Values{"fields": {"id"}}, query.DefaultLimits)
		if _, err := e.One(r.Context(), a.DB, "tsuzuri_files", id, q, c.Perms); err != nil {
			writeError(w, r, &Error{Status: 404, Code: "not_found", Message: "file not found"})
			return
		}
		var f fileRow
		var tus *string
		err = a.DB.QueryRow(r.Context(), `SELECT id::text, storage, coalesce(filename_disk, id::text), coalesce(type, 'application/octet-stream'),
			filename_download, coalesce(checksum, ''), focal_point_x, focal_point_y, modified_on, tus_id FROM public.tsuzuri_files WHERE id = $1`, id).
			Scan(&f.ID, &f.Storage, &f.Key, &f.Type, &f.Filename, &f.Checksum, &f.FocalX, &f.FocalY, &f.Modified, &tus)
		if err != nil || tus != nil {
			writeError(w, r, &Error{Status: 404, Code: "not_found", Message: "file not found"})
			return
		}
		params, err := a.transformParams(r, f)
		if err != nil {
			fail(w, r, err)
			return
		}
		d, err := a.Storage.Get(f.Storage)
		if err != nil {
			fail(w, r, err)
			return
		}
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Content-Security-Policy", "default-src 'none'; img-src 'self' data:; style-src 'unsafe-inline'; sandbox")
		h.Set("Cache-Control", "private, no-cache")
		disposition := "inline"
		if r.URL.Query().Get("download") != "" || risky[f.Type] {
			disposition = "attachment"
		}
		name := f.Filename
		if name == "" {
			name = f.ID
		}
		if params == nil {
			obj, info, err := d.Open(r.Context(), f.Key)
			if err != nil {
				writeError(w, r, &Error{Status: 404, Code: "not_found", Message: "the file's bytes are missing"})
				return
			}
			defer obj.Close()
			h.Set("Content-Type", f.Type)
			h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": name}))
			if f.Checksum != "" {
				h.Set("ETag", `"`+f.Checksum+`"`)
			}
			http.ServeContent(w, r, "", info.Modified, obj)
			return
		}
		out, outType, err := a.transformed(r.Context(), d, f, *params)
		if err != nil {
			fail(w, r, err)
			return
		}
		h.Set("Content-Type", outType)
		h.Set("Vary", "Accept")
		ext := map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "image/avif": ".avif", "image/tiff": ".tiff"}[outType]
		h.Set("Content-Disposition", mime.FormatMediaType(disposition, map[string]string{"filename": strings.TrimSuffix(name, path.Ext(name)) + ext}))
		sum := sha256.Sum256([]byte(f.Checksum + params.Key()))
		h.Set("ETag", `"`+hex.EncodeToString(sum[:16])+`"`)
		http.ServeContent(w, r, "", f.Modified, bytesReader(out))
	}
	fuego.GetStd(a.server.F, "/assets/{id}", a.withCaller(http.HandlerFunc(serve)).ServeHTTP, fuego.OptionHide())
	fuego.GetStd(a.server.F, "/assets/{id}/{filename}", a.withCaller(http.HandlerFunc(serve)).ServeHTTP, fuego.OptionHide())
}

// transformParams reads the query: nil means the original.
func (a *App) transformParams(r *http.Request, f fileRow) (*imaging.Params, error) {
	q := r.URL.Query()
	keys := []string{"width", "height", "fit", "quality", "format", "withoutEnlargement"}
	asked := q.Get("key") != ""
	for _, k := range keys {
		if q.Get(k) != "" {
			asked = true
		}
	}
	if !asked {
		return nil, nil
	}
	if !imaging.Transformable(f.Type) {
		return nil, BadRequest("invalid_query", "This file can't be transformed; request it without transform parameters.", nil)
	}
	var policy string
	var raw []byte
	if err := a.DB.QueryRow(r.Context(), `SELECT storage_asset_transform, storage_asset_presets FROM public.tsuzuri_settings`).Scan(&policy, &raw); err != nil {
		return nil, err
	}
	if policy == "none" {
		return nil, &Error{Status: 403, Code: "forbidden", Message: "Asset transforms are turned off."}
	}
	var presets []preset
	_ = json.Unmarshal(raw, &presets)
	p := imaging.Params{FocalX: f.FocalX, FocalY: f.FocalY}
	if key := q.Get("key"); key != "" {
		var found *preset
		for i := range presets {
			if presets[i].Key == key {
				found = &presets[i]
			}
		}
		if found == nil {
			return nil, BadRequest("invalid_query", fmt.Sprintf("No asset preset named %q.", key), nil)
		}
		p.Width, p.Height, p.Fit, p.Quality, p.Format = found.Width, found.Height, found.Fit, found.Quality, found.Format
		p.Enlarge = found.WithoutEnlargement != nil && !*found.WithoutEnlargement
		if len(q) > 1 && policy == "presets" {
			for _, k := range keys {
				if q.Get(k) != "" {
					return nil, &Error{Status: 403, Code: "forbidden", Message: "Only asset presets are allowed here."}
				}
			}
		}
	} else {
		if policy == "presets" {
			return nil, &Error{Status: 403, Code: "forbidden", Message: "Only asset presets are allowed here."}
		}
		var err error
		atoi := func(k string) int {
			if err != nil || q.Get(k) == "" {
				return 0
			}
			var n int
			n, err = strconv.Atoi(q.Get(k))
			return n
		}
		p.Width, p.Height, p.Quality = atoi("width"), atoi("height"), atoi("quality")
		if err != nil {
			return nil, BadRequest("invalid_query", "width, height and quality must be whole numbers.", nil)
		}
		p.Fit, p.Format = q.Get("fit"), q.Get("format")
		p.Enlarge = q.Get("withoutEnlargement") == "false"
	}
	if p.Format == "auto" {
		accept := r.Header.Get("Accept")
		switch {
		case strings.Contains(accept, "image/avif"):
			p.Format = "avif"
		case strings.Contains(accept, "image/webp"):
			p.Format = "webp"
		default:
			p.Format = ""
		}
	}
	if err := p.Validate(); err != nil {
		return nil, BadRequest("invalid_query", err.Error(), nil)
	}
	return &p, nil
}

// transformed renders (or reads from the cache) one transform.
func (a *App) transformed(ctx context.Context, d storage.Driver, f fileRow, p imaging.Params) ([]byte, string, error) {
	sum := sha256.Sum256([]byte(f.Checksum + "\x00" + p.Key()))
	name := f.ID + "-" + hex.EncodeToString(sum[:12])
	cache, _ := a.assetCache()
	if cache != nil {
		defer cache.Close()
		if b, err := cache.ReadFile(name); err == nil && len(b) > 0 {
			t, _ := cache.ReadFile(name + ".type")
			return b, string(t), nil
		}
	}
	// Wait for a slot before reading the original, so queued requests don't
	// each hold a full copy of it.
	slots := a.transformSlots()
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
	defer func() { <-slots }()
	obj, _, err := d.Open(ctx, f.Key)
	if err != nil {
		return nil, "", &Error{Status: 404, Code: "not_found", Message: "the file's bytes are missing"}
	}
	src, err := io.ReadAll(io.LimitReader(obj, 256<<20))
	obj.Close()
	if err != nil {
		return nil, "", err
	}
	out, t, err := imaging.Transform(src, p)
	if err != nil {
		return nil, "", BadRequest("invalid_query", "The image couldn't be transformed: "+err.Error(), nil)
	}
	if cache != nil {
		_ = cache.WriteFile(name+".type", []byte(t), 0o600)
		_ = cache.WriteFile(name, out, 0o600)
	}
	return out, t, nil
}

func (a *App) assetCache() (*os.Root, error) {
	if a.CacheDir == "" {
		return nil, errors.New("no cache")
	}
	if err := os.MkdirAll(a.CacheDir, 0o700); err != nil {
		return nil, err
	}
	return os.OpenRoot(a.CacheDir)
}

// purgeAssetCache drops a file's transforms after a replace or delete.
func (a *App) purgeAssetCache(id string) {
	root, err := a.assetCache()
	if err != nil {
		return
	}
	defer root.Close()
	dir, err := root.Open(".")
	if err != nil {
		return
	}
	names, _ := dir.Readdirnames(-1)
	dir.Close()
	for _, n := range names {
		if strings.HasPrefix(n, id+"-") {
			_ = root.Remove(n)
		}
	}
}

func bytesReader(b []byte) io.ReadSeeker { return strings.NewReader(string(b)) }
