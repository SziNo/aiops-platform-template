// Package redact removes secrets and personal data from text before it leaves the cluster (to the model): tokens,
// keys, passwords, e-mail addresses, IP addresses. What it cannot recognize it leaves alone, so the evidence given to
// the model is also cut short and fenced (pipeline.WithModel).
package redact

import "regexp"

var rules = []struct {
	re   *regexp.Regexp
	with string
}{
	// a JSON Web Token: three base64url parts, the first starting with eyJ ({")
	{regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`), "[token]"},
	// Authorization: Bearer ...
	{regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/=-]{8,}`), "${1}[token]"},
	// AWS access key ids
	{regexp.MustCompile(`\b(AKIA|ASIA)[0-9A-Z]{16}\b`), "[aws-key]"},
	// a password in a URL: scheme://user:password@host
	{regexp.MustCompile(`(://[^/\s:@]+):[^/\s@]+@`), "${1}:[password]@"},
	// key=value or key: value for the usual names of secrets
	{regexp.MustCompile(`(?i)\b(password|passwd|pwd|secret|token|api[_-]?key|access[_-]?key|client[_-]?secret)(["']?\s*[=:]\s*["']?)[^\s"',;&]+`), "${1}${2}[redacted]"},
	// e-mail addresses
	{regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9.-]+\.[A-Za-z]{2,}`), "[email]"},
	// IPv4 addresses
	{regexp.MustCompile(`\b(?:(?:25[0-5]|2[0-4]\d|1?\d?\d)\.){3}(?:25[0-5]|2[0-4]\d|1?\d?\d)\b`), "[ip]"},
}

// Text returns s with every recognized secret or personal datum replaced by a placeholder.
func Text(s string) string {
	for _, r := range rules {
		s = r.re.ReplaceAllString(s, r.with)
	}
	return s
}
