package web

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// The controller's Content-Security-Policy allows scripts from its own origin
// only, so the browser silently drops an inline script in the page shell.
func TestIndexHasNoInlineScript(t *testing.T) {
	page, err := os.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	tags := regexp.MustCompile(`(?s)<script\b[^>]*>`).FindAllString(string(page), -1)
	if len(tags) == 0 {
		t.Fatal("no script tag found")
	}
	for _, tag := range tags {
		if !strings.Contains(tag, " src=") {
			t.Fatalf("inline script would be blocked by the script-src policy: %s", tag)
		}
	}
	if _, err := os.Stat("public/theme-init.js"); err != nil {
		t.Fatalf("pre-paint theme script: %v", err)
	}
}
