package api

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strings"

	"github.com/go-fuego/fuego"
)

// publicSettings are shown to everyone (login page, theme); the rest of
// the row needs app access.
var publicSettings = []string{"project_name", "project_descriptor", "project_url", "project_color", "project_logo",
	"public_foreground", "public_background", "public_favicon", "public_note", "powered_by", "default_appearance",
	"default_theme_light", "default_theme_dark", "theme_light_overrides", "theme_dark_overrides", "contrast_guard",
	"custom_css", "default_language", "collaborative_editing"}

var allSettings = append(append([]string{}, publicSettings...), "storage_asset_transform", "storage_asset_presets",
	"files_mime_type_allow_list", "storage_default_folder", "mcp_enabled", "mcp_allow_deletes", "mcp_allow_schema",
	"mcp_prompts_collection", "mcp_system_prompt", "ai_assistant_enabled", "ai_assistant_provider", "ai_assistant_model",
	"ai_translation_enabled", "ai_translation_provider", "ai_translation_model", "ai_translation_style", "ai_embeddings_provider",
	"ai_embeddings_model", "ai_monthly_token_budget", "ai_blocked_collections", "modified_on", "modified_by")

// settingsWritable: column → SQL cast.
var settingsWritable = map[string]string{
	"project_name": "text", "project_descriptor": "text", "project_url": "text", "project_color": "text",
	"project_logo": "uuid", "public_foreground": "uuid", "public_background": "uuid", "public_favicon": "uuid",
	"public_note": "text", "powered_by": "boolean", "default_appearance": "text", "default_theme_light": "text",
	"default_theme_dark": "text", "theme_light_overrides": "jsonb", "theme_dark_overrides": "jsonb",
	"contrast_guard": "boolean", "custom_css": "text", "default_language": "text",
	"storage_asset_transform": "text", "storage_asset_presets": "jsonb", "files_mime_type_allow_list": "text[]",
	"storage_default_folder": "uuid", "collaborative_editing": "boolean",
	"ai_assistant_enabled": "boolean", "ai_assistant_provider": "uuid", "ai_assistant_model": "text", "ai_translation_enabled": "boolean",
	"ai_translation_provider": "uuid", "ai_translation_model": "text", "ai_translation_style": "text", "ai_embeddings_provider": "uuid",
	"ai_embeddings_model": "text", "ai_monthly_token_budget": "integer", "ai_blocked_collections": "text[]",
	"mcp_enabled": "boolean", "mcp_allow_deletes": "boolean", "mcp_allow_schema": "boolean", "mcp_prompts_collection": "text", "mcp_system_prompt": "text",
}

var themeName = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

func (a *App) readSettings(r *http.Request, cols []string) (map[string]any, error) {
	parts := make([]string, len(cols))
	for i, c := range cols {
		parts[i] = "'" + c + "', " + quoteIdent(c)
	}
	var raw []byte
	if err := a.DB.QueryRow(r.Context(), "SELECT json_build_object("+strings.Join(parts, ", ")+") FROM public.tsuzuri_settings").Scan(&raw); err != nil {
		return nil, err
	}
	var out map[string]any
	return out, json.Unmarshal(raw, &out)
}

func (a *App) settingsRoutes() {
	tag := fuego.OptionTags("Settings")
	a.std("GET", "/settings", func(w http.ResponseWriter, r *http.Request) {
		c, err := a.caller(r)
		if err != nil {
			fail(w, r, err)
			return
		}
		if c.Principal == nil || !c.Set.App() {
			fail(w, r, &Error{Status: 403, Code: "forbidden", Message: "Settings need studio access."})
			return
		}
		s, err := a.readSettings(r, allSettings)
		if err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, s)
	}, fuego.OptionSummary("Read project settings"), tag)

	a.std("PATCH", "/settings", func(w http.ResponseWriter, r *http.Request) {
		if !a.requireAdmin(w, r) {
			return
		}
		c, _ := a.caller(r)
		var in map[string]any
		if err := readJSON(r, &in); err != nil {
			fail(w, r, err)
			return
		}
		args := []any{c.User()}
		sets := []string{"modified_on = clock_timestamp()", "modified_by = $1"}
		for k, v := range in {
			cast, ok := settingsWritable[k]
			if !ok {
				fail(w, r, &Error{Status: 400, Code: "invalid_payload", Message: "unknown or read-only setting " + k, Details: map[string]any{"field": k}})
				return
			}
			if msg := checkSetting(k, v); msg != "" {
				fail(w, r, &Error{Status: 400, Code: "invalid_payload", Message: msg, Details: map[string]any{"field": k}})
				return
			}
			switch t := v.(type) {
			case []any:
				if cast == "text[]" {
					list := make([]string, len(t))
					for i, x := range t {
						list[i], _ = x.(string)
					}
					v = list
				} else {
					b, _ := json.Marshal(t)
					v = string(b)
				}
			case map[string]any:
				b, _ := json.Marshal(t)
				v = string(b)
			case json.Number:
				v = t.String()
			}
			args = append(args, v)
			sets = append(sets, quoteIdent(k)+" = $"+itoa(len(args))+"::"+cast)
		}
		if _, err := a.DB.Exec(r.Context(), "UPDATE public.tsuzuri_settings SET "+strings.Join(sets, ", "), args...); err != nil {
			fail(w, r, err)
			return
		}
		s, err := a.readSettings(r, allSettings)
		if err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, s)
	}, fuego.OptionSummary("Update project settings"), tag)

	a.std("GET", "/permissions/me", func(w http.ResponseWriter, r *http.Request) {
		c, err := a.caller(r)
		if err != nil {
			fail(w, r, err)
			return
		}
		WriteOK(w, r, 200, map[string]any{"admin": c.Set.Admin(), "app": c.Set.App(), "collections": c.Set.Summary()})
	}, fuego.OptionSummary("Summarize the caller's access"), fuego.OptionTags("Access"))
}

// checkSetting validates values the database constraints would reject
// with a less helpful message.
func checkSetting(k string, v any) string {
	s, isString := v.(string)
	switch k {
	case "project_color":
		if !isString || !regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`).MatchString(s) {
			return "project_color must be a hex color like #2F5BEA"
		}
	case "default_appearance":
		if s != "auto" && s != "light" && s != "dark" {
			return "default_appearance must be auto, light or dark"
		}
	case "default_theme_light", "default_theme_dark":
		if !themeName.MatchString(s) {
			return k + " must be a theme id"
		}
	case "project_name":
		if !isString || strings.TrimSpace(s) == "" {
			return "project_name can't be empty"
		}
	case "theme_light_overrides", "theme_dark_overrides":
		if _, ok := v.(map[string]any); !ok && v != nil {
			return k + " must be an object of token values"
		}
	case "storage_asset_transform":
		if s != "all" && s != "presets" && s != "none" {
			return "storage_asset_transform must be all, presets or none"
		}
	case "storage_asset_presets":
		if _, ok := v.([]any); !ok && v != nil {
			return "storage_asset_presets must be a list of presets"
		}
	case "files_mime_type_allow_list":
		if _, ok := v.([]any); !ok && v != nil {
			return "files_mime_type_allow_list must be a list of MIME patterns"
		}
	case "powered_by", "contrast_guard", "collaborative_editing", "mcp_enabled", "mcp_allow_deletes", "mcp_allow_schema",
		"ai_assistant_enabled", "ai_translation_enabled":
		if _, ok := v.(bool); !ok {
			return k + " must be true or false"
		}
	}
	return ""
}
