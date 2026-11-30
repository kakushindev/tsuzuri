package runtime

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

const maxBody = 16 << 10

// credentials extracts the raw session cookie and bearer token. Anything
// ambiguous or malformed is rejected (ok=false) rather than ignored: net/http's
// cookie parser drops invalid values, which would silently downgrade a request
// to anonymous. sawCookie reports whether a session cookie was offered at all.
func credentials(r *http.Request) (cookie, bearer string, sawCookie, ok bool) {
	var cookies []string
	for _, line := range r.Header.Values("Cookie") {
		for pair := range strings.SplitSeq(line, ";") {
			name, value, _ := strings.Cut(pair, "=")
			if strings.TrimSpace(name) == sessionCookie {
				cookies = append(cookies, strings.TrimSpace(value))
			}
		}
	}
	sawCookie = len(cookies) != 0
	auth := r.Header.Values("Authorization")
	switch {
	case len(cookies) > 1 || len(auth) > 1 || len(cookies) == 1 && len(auth) == 1:
		return "", "", sawCookie, false
	case len(cookies) == 1:
		if !opaque(cookies[0]) {
			return "", "", sawCookie, false
		}
		return cookies[0], "", sawCookie, true
	case len(auth) == 1:
		scheme, token, found := strings.Cut(auth[0], " ")
		if !found || !strings.EqualFold(scheme, "Bearer") || !opaque(token) {
			return "", "", false, false
		}
		return "", token, false, true
	}
	return "", "", false, true
}

// opaque accepts the URL-safe characters used by generated secrets.
func opaque(s string) bool {
	if s == "" || len(s) > 512 {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.' || c == '~') {
			return false
		}
	}
	return true
}

// decodeBody strictly reads one JSON object (≤16 KiB, application/json,
// no duplicate or unknown members, no trailing data) into dst. Members in
// required must be present; only members in nullable may be null.
func decodeBody(x *exchange, dst any, required []string, nullable ...string) bool {
	ct := x.r.Header.Values("Content-Type")
	if len(ct) != 1 || !isJSON(ct[0]) {
		x.fail(http.StatusUnsupportedMediaType, "unsupported_media_type", "Send an application/json body.")
		return false
	}
	body, err := io.ReadAll(http.MaxBytesReader(x.w, x.r.Body, maxBody))
	if err != nil {
		message := "The request body could not be read."
		if _, ok := errors.AsType[*http.MaxBytesError](err); ok {
			message = "The request body exceeds 16 KiB."
		}
		x.invalid(map[string]string{"body": message})
		return false
	}
	present, fields := scanObject(body)
	if fields != nil {
		x.invalid(fields)
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		x.invalid(decodeProblem(err))
		return false
	}
	fields = map[string]string{}
	for _, name := range required {
		if _, ok := present[name]; !ok {
			fields[name] = "Required."
		}
	}
	for name, nonNull := range present {
		if !nonNull && !slices.Contains(nullable, name) {
			fields[name] = "Must not be null."
		}
	}
	if len(fields) != 0 {
		x.invalid(fields)
		return false
	}
	return true
}

func isJSON(contentType string) bool {
	mt, params, err := mime.ParseMediaType(contentType)
	if err != nil || mt != "application/json" {
		return false
	}
	for k, v := range params {
		if k != "charset" || !strings.EqualFold(v, "utf-8") {
			return false
		}
	}
	return true
}

// scanObject validates the top-level shape and reports each member as
// present (true when non-null). encoding/json would accept duplicates.
func scanObject(body []byte) (map[string]bool, map[string]string) {
	malformed := map[string]string{"body": "Send one well-formed JSON object."}
	d := json.NewDecoder(bytes.NewReader(body))
	if t, err := d.Token(); err != nil || t != json.Delim('{') {
		return nil, malformed
	}
	present := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		if err != nil || !ok {
			return nil, malformed
		}
		if _, dup := present[key]; dup {
			return nil, map[string]string{key: "Duplicate field."}
		}
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return nil, malformed
		}
		present[key] = !bytes.Equal(bytes.TrimSpace(v), []byte("null"))
	}
	if _, err := d.Token(); err != nil {
		return nil, malformed
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, malformed
	}
	return present, nil
}

func decodeProblem(err error) map[string]string {
	if typeErr, ok := errors.AsType[*json.UnmarshalTypeError](err); ok && typeErr.Field != "" {
		name, _, _ := strings.Cut(typeErr.Field, ".")
		return map[string]string{name: "Invalid type."}
	}
	if name, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		if unquoted, err := strconv.Unquote(name); err == nil {
			return map[string]string{unquoted: "Unknown field."}
		}
	}
	return map[string]string{"body": "Send one well-formed JSON object."}
}

// pageQuery reads the list parameters: limit (1–100, default 50), an opaque
// cursor and the named extra parameters (each at most once, any value).
// Unknown or repeated parameters are rejected.
func pageQuery(x *exchange, extra ...string) (int, string, map[string]string, bool) {
	q, err := url.ParseQuery(x.r.URL.RawQuery)
	if err != nil {
		x.invalid(map[string]string{"query": "Malformed query string."})
		return 0, "", nil, false
	}
	fields, extras := map[string]string{}, map[string]string{}
	limit, cursor := 50, ""
	for k, v := range q {
		switch {
		case k != "limit" && k != "cursor" && !slices.Contains(extra, k):
			fields[k] = "Unknown query parameter."
		case len(v) != 1:
			fields[k] = "Give this parameter once."
		case k == "limit":
			n, err := strconv.Atoi(v[0])
			if err != nil || n < 1 || n > 100 || strconv.Itoa(n) != v[0] {
				fields[k] = "Use an integer from 1 to 100."
			}
			limit = n
		case k != "cursor":
			extras[k] = v[0]
		case v[0] == "" || len(v[0]) > 512:
			fields[k] = "Invalid cursor."
		default:
			cursor = v[0]
		}
	}
	if len(fields) != 0 {
		x.invalid(fields)
		return 0, "", nil, false
	}
	return limit, cursor, extras, true
}
