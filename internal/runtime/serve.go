package runtime

import (
	"io/fs"
	"net/http"
	"os"
	"path"
	"strings"
)

// hasShell reports whether the studio build has its single-page shell.
func hasShell(root *os.Root) bool {
	f, err := root.Open("index.html")
	if err != nil {
		return false
	}
	defer f.Close()
	stat, err := f.Stat()
	return err == nil && stat.Mode().IsRegular() && stat.Size() > 0
}

type responseStatus struct {
	http.ResponseWriter
	status int
}

func (w *responseStatus) WriteHeader(n int) { w.status = n; w.ResponseWriter.WriteHeader(n) }

// Unwrap lets http.ResponseController reach Flush (log streams).
func (w *responseStatus) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// serveFile serves a regular file from root, refusing hidden segments and
// anything that would leave the root.
func serveFile(w http.ResponseWriter, r *http.Request, root *os.Root, name string) {
	if !fs.ValidPath(name) || strings.Contains(name, "\\") {
		http.NotFound(w, r)
		return
	}
	for segment := range strings.SplitSeq(name, "/") {
		if strings.HasPrefix(segment, ".") {
			http.NotFound(w, r)
			return
		}
	}
	f, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	s, err := f.Stat()
	if err != nil || !s.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	http.ServeContent(w, r, path.Base(name), s.ModTime(), f)
}
