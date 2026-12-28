package redact

import (
	"strings"
	"testing"
)

func TestText(t *testing.T) {
	for in, mustNot := range map[string]string{ // #nosec G101 -- fake secrets, to test that they are removed
		"Authorization: Bearer abcdefghijklmnop1234":                      "abcdefghijklmnop1234",
		"token eyJhbGciOiJSUzI1NiJ9.eyJzdWIiOiIxMjM0In0.c2lnbmF0dXJlc2ln": "eyJhbGciOiJSUzI1NiJ9",
		"key AKIAIOSFODNN7EXAMPLE used":                                   "AKIAIOSFODNN7EXAMPLE",
		"postgres://app:s3cr3t@db:5432/x":                                 "s3cr3t",
		`{"password":"hunter2"}`:                                          "hunter2",
		"api_key=abc123def":                                               "abc123def",
		"mail from jane.doe@example.com failed":                           "jane.doe@example.com",
		"from 172.19.0.10 to 10.0.4.7":                                    "172.19.0.10",
	} {
		if out := Text(in); strings.Contains(out, mustNot) {
			t.Errorf("%q -> %q still has %q", in, out, mustNot)
		}
	}
	keep := "GET /cart/items 500 in 12 ms: unexpected null price for item sku-4411"
	if out := Text(keep); out != keep {
		t.Errorf("an ordinary line changed: %q", out)
	}
}
