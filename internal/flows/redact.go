package flows

import (
	"regexp"
	"time"

	"github.com/robfig/cron/v3"
)

var secretKey = regexp.MustCompile(`(?i)(password|passwd|secret|token|authorization|cookie|api[_-]?key|private[_-]?key|credential)`)

// Redacted replaces secret values in run logs.
const Redacted = "--redacted--"

// Redact copies v with values under secret-looking keys replaced, for run
// logs (FLW-4).
func Redact(v any) any {
	switch t := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, c := range t {
			if secretKey.MatchString(k) && c != nil {
				out[k] = Redacted
				continue
			}
			out[k] = Redact(c)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, c := range t {
			out[i] = Redact(c)
		}
		return out
	}
	return v
}

// RedactSteps redacts every step's options and result. JWT secrets and
// tokens, request headers and env values all pass through here.
func RedactSteps(steps []Step) []Step {
	out := make([]Step, len(steps))
	for i, s := range steps {
		s.Options = Redact(Normalize(s.Options))
		s.Result = Redact(Normalize(s.Result))
		if s.Type == "request" {
			if m, ok := s.Options.(map[string]any); ok {
				if hs, ok := m["headers"].([]any); ok {
					for _, h := range hs {
						if hm, ok := h.(map[string]any); ok {
							hm["value"] = Redacted
						}
					}
				}
			}
		}
		out[i] = s
	}
	return out
}

var cronParser = cron.NewParser(cron.SecondOptional | cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// NextRun returns the next time a cron expression fires after t. Like
// the reference CMS, six fields mean the first is seconds.
func NextRun(expr string, t time.Time) (time.Time, error) {
	s, err := cronParser.Parse(expr)
	if err != nil {
		return time.Time{}, err
	}
	return s.Next(t), nil
}
