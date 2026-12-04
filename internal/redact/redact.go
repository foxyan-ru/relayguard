// Package redact removes obvious personal data from text before it is logged,
// and detects it so the classifier can route a request to the sensitive route.
// This is pattern matching, not a compliance guarantee.
package redact

import "regexp"

var patterns = []struct {
	name string
	re   *regexp.Regexp
}{
	{"EMAIL", regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)},
	{"API_KEY", regexp.MustCompile(`\b(sk|pk|rk)-[A-Za-z0-9_\-]{16,}\b`)},
	{"SSN", regexp.MustCompile(`\b\d{3}-\d{2}-\d{4}\b`)},
	{"CARD", regexp.MustCompile(`\b(?:\d[ -]?){13,16}\b`)},
	{"PHONE", regexp.MustCompile(`\+?\d{1,3}[ .\-]?\(?\d{2,4}\)?[ .\-]?\d{3}[ .\-]?\d{3,4}\b`)},
}

func Redact(s string) string {
	for _, p := range patterns {
		s = p.re.ReplaceAllString(s, "[REDACTED_"+p.name+"]")
	}
	return s
}

func HasPII(s string) bool {
	for _, p := range patterns {
		if p.re.MatchString(s) {
			return true
		}
	}
	return false
}
