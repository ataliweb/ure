package crypto

import (
	"regexp"
	"strings"
)

const Redacted = "[REDACTED]"

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9\-._~+/]+=*`),
	// Greedy up to the last @ before a space, slash or quote: passwords may contain @ themselves.
	regexp.MustCompile(`(?i)([a-z][a-z0-9+.\-]*://[^:/@\s]*:)([^\s/"']+)(@)`),
	regexp.MustCompile(`(?i)((?:password|passphrase|token|secret|api_key|apikey|access_key|master_key|private_key)["']?\s*[=:]\s*)("(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'|[^\s&"',;]+)`),
	regexp.MustCompile(`(?i)(authorization["']?\s*[:=]\s*["']?)([^"',}\s]+)`),
}

var sensitiveKeys = map[string]bool{
	"password":          true,
	"passphrase":        true,
	"token":             true,
	"api_token":         true,
	"secret":            true,
	"secret_access_key": true,
	"api_key":           true,
	"apikey":            true,
	"master_key":        true,
	"private_key":       true,
	"authorization":     true,
	"dsn":               true,
	"postgres_dsn":      true,
}

// ScrubString redacts secrets, bearer tokens, DSN passwords, and sensitive key/value pairs from logs.
func ScrubString(s string) string {
	if s == "" {
		return s
	}
	out := s
	out = secretPatterns[0].ReplaceAllString(out, "${1}"+Redacted)
	out = secretPatterns[1].ReplaceAllString(out, "${1}"+Redacted+"${3}")
	out = secretPatterns[2].ReplaceAllString(out, "${1}"+Redacted)
	out = secretPatterns[3].ReplaceAllString(out, "${1}"+Redacted)
	return out
}

// ScrubMap returns a deep copy of m with sensitive keys and secret string values redacted.
func ScrubMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for k, v := range m {
		if sensitiveKeys[strings.ToLower(k)] {
			out[k] = Redacted
			continue
		}
		out[k] = scrubValue(v)
	}
	return out
}

func scrubValue(v any) any {
	switch tv := v.(type) {
	case string:
		return ScrubString(tv)
	case map[string]any:
		return ScrubMap(tv)
	case []any:
		cp := make([]any, len(tv))
		for i, item := range tv {
			cp[i] = scrubValue(item)
		}
		return cp
	default:
		return v
	}
}
