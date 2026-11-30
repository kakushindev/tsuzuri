package runtime

import (
	"encoding/json"
	"net/http/httptest"
	"testing"
)

func TestFinalEmptyPage(t *testing.T) {
	zero := int64(0)
	for _, total := range []*int64{nil, &zero} {
		w := httptest.NewRecorder()
		writeREST(w, 200, responseMeta{"req", &pagination{Limit: 25, Total: total}}, []int{}, nil)
		var page struct {
			Meta struct {
				RequestID  string                     `json:"requestId"`
				Pagination map[string]json.RawMessage `json:"pagination"`
			} `json:"meta"`
			Data  json.RawMessage `json:"data"`
			Error json.RawMessage `json:"error"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		p := page.Meta.Pagination
		if string(p["nextCursor"]) != "null" || string(p["hasMore"]) != "false" || string(p["limit"]) != "25" || string(page.Data) != "[]" || string(page.Error) != "null" || page.Meta.RequestID != w.Header().Get("X-Request-ID") {
			t.Fatalf("invalid terminal page: %s", w.Body)
		}
		if raw, ok := p["total"]; ok != (total != nil) || ok && string(raw) != "0" {
			t.Fatalf("requested zero total must be distinguishable from no count: %s", w.Body)
		}
	}
}
