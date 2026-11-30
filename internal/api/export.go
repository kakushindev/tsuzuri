package api

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Export (PRD CNT-9): GET /items/{collection}?export=csv|csv_excel|json|xml|yaml
// returns the matching items as a file instead of an envelope, with the same
// fields, filter, search, sort and limit (no limit means every item) and the
// caller's permissions. Nested values are flattened to JSON in CSV cells.

var exportTypes = map[string]struct{ mime, ext string }{
	"csv":       {"text/csv; charset=utf-8", "csv"},
	"csv_excel": {"text/csv; charset=utf-8", "csv"},
	"json":      {"application/json; charset=utf-8", "json"},
	"xml":       {"application/xml; charset=utf-8", "xml"},
	"yaml":      {"application/yaml; charset=utf-8", "yaml"},
}

// row keeps the key order of a JSON object.
type row struct {
	keys   []string
	values map[string]any
}

func decodeRows(raw []byte) ([]row, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if _, err := dec.Token(); err != nil { // [
		return nil, err
	}
	var out []row
	for dec.More() {
		if _, err := dec.Token(); err != nil { // {
			return nil, err
		}
		r := row{values: map[string]any{}}
		for dec.More() {
			t, err := dec.Token()
			if err != nil {
				return nil, err
			}
			k := t.(string)
			var v any
			if err := dec.Decode(&v); err != nil {
				return nil, err
			}
			r.keys = append(r.keys, k)
			r.values[k] = v
		}
		if _, err := dec.Token(); err != nil { // }
			return nil, err
		}
		out = append(out, r)
	}
	return out, nil
}

func cell(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	case json.Number:
		return t.String()
	case bool:
		if t {
			return "true"
		}
		return "false"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

var xmlName = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

func writeExport(w http.ResponseWriter, collection, format string, raw []byte) error {
	rows, err := decodeRows(raw)
	if err != nil {
		return err
	}
	var columns []string
	seen := map[string]bool{}
	for _, r := range rows {
		for _, k := range r.keys {
			if !seen[k] {
				seen[k] = true
				columns = append(columns, k)
			}
		}
	}
	var buf bytes.Buffer
	switch format {
	case "csv", "csv_excel":
		if format == "csv_excel" {
			buf.WriteString("\xef\xbb\xbf") // UTF-8 BOM so Excel reads the encoding
		}
		cw := csv.NewWriter(&buf)
		_ = cw.Write(columns)
		for _, r := range rows {
			rec := make([]string, len(columns))
			for i, c := range columns {
				rec[i] = cell(r.values[c])
			}
			_ = cw.Write(rec)
		}
		cw.Flush()
	case "json":
		buf.Write(raw)
	case "yaml":
		list := make([]yaml.Node, 0, len(rows))
		for _, r := range rows {
			n := yaml.Node{Kind: yaml.MappingNode}
			for _, k := range r.keys {
				var v yaml.Node
				_ = v.Encode(plain(r.values[k]))
				n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k}, &v)
			}
			list = append(list, n)
		}
		doc := yaml.Node{Kind: yaml.SequenceNode}
		for i := range list {
			doc.Content = append(doc.Content, &list[i])
		}
		enc := yaml.NewEncoder(&buf)
		_ = enc.Encode(&doc)
		_ = enc.Close()
	case "xml":
		buf.WriteString(xml.Header + "<data>\n")
		for _, r := range rows {
			buf.WriteString("  <item>\n")
			for _, k := range r.keys {
				name := xmlName.ReplaceAllString(k, "_")
				fmt.Fprintf(&buf, "    <%s>", name)
				_ = xml.EscapeText(&buf, []byte(cell(r.values[k])))
				fmt.Fprintf(&buf, "</%s>\n", name)
			}
			buf.WriteString("  </item>\n")
		}
		buf.WriteString("</data>\n")
	}
	t := exportTypes[format]
	name := fmt.Sprintf("%s-%s.%s", collection, time.Now().UTC().Format("20060102-150405"), t.ext)
	w.Header().Set("Content-Type", t.mime)
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, strings.ReplaceAll(name, `"`, "")))
	w.Header().Set("Cache-Control", "private, no-store")
	_, err = w.Write(buf.Bytes())
	return err
}

// plain turns json.Number into float64/int64 for the YAML encoder.
func plain(v any) any {
	switch t := v.(type) {
	case json.Number:
		if i, err := t.Int64(); err == nil {
			return i
		}
		if f, err := t.Float64(); err == nil {
			return f
		}
		return t.String()
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, x := range t {
			out[k] = plain(x)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, x := range t {
			out[i] = plain(x)
		}
		return out
	}
	return v
}
