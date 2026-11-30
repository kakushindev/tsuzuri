package runtime

import (
	"testing"
	"time"
)

func TestCacheConfig(t *testing.T) {
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	cfg, err := cacheConfig(env(map[string]string{"CACHE_ENABLED": "true", "CACHE_TTL": "1d", "CACHE_STATUS_HEADER": "X-Cache",
		"CACHE_CONTROL_RULES": `{"/items/articles": "public, max-age=60"}`}))
	if err != nil || !cfg.Enabled || !cfg.AutoPurge || cfg.TTL != 24*time.Hour || cfg.Control["/items/articles"] != "public, max-age=60" || cfg.Redis != nil {
		t.Fatalf("config: %+v %v", cfg, err)
	}
	for name, bad := range map[string]map[string]string{
		"ttl":   {"CACHE_TTL": "soon"},
		"store": {"CACHE_STORE": "disk"},
		"redis": {"CACHE_ENABLED": "true", "CACHE_STORE": "redis", "REDIS": "nope"},
		"rules": {"CACHE_CONTROL_RULES": "[1]"},
		"size":  {"CACHE_VALUE_MAX_SIZE": "-1"},
	} {
		if _, err := cacheConfig(env(bad)); err == nil {
			t.Errorf("%s: accepted %v", name, bad)
		}
	}
	if cfg, _ := cacheConfig(env(map[string]string{"CACHE_AUTO_PURGE": "false"})); cfg.AutoPurge || cfg.Enabled {
		t.Errorf("defaults: %+v", cfg)
	}
}
