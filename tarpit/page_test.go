package main

import (
	"bytes"
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

const fullSize = 512 * 45

var linkPattern = regexp.MustCompile(`/sys-portal/[0-9a-f]{8}/[a-z-]+`)

func TestPageIsDeterministic(t *testing.T) {
	first, _ := page("/sys-portal/", fullSize)
	again, _ := page("/sys-portal/", fullSize)
	other, _ := page("/sys-portal/x", fullSize)
	if !bytes.Equal(first, again) {
		t.Error("same path, different page")
	}
	if bytes.Equal(first, other) {
		t.Error("different paths, same page")
	}
}

func TestPageSizeLinksAndType(t *testing.T) {
	for path, want := range map[string]string{
		"/sys-portal/":                      htmlType,
		"/wp-login.php":                     htmlType,
		"/actuator/env":                     jsonType,
		"/sys-portal/0a1b2c3d/internal-api": jsonType,
		"/.env":                             textType,
		"/.git/config":                      textType,
		"/backup.sql":                       textType,
	} {
		body, ctype := page(path, fullSize)
		if ctype != want {
			t.Errorf("%s: type %q, want %q", path, ctype, want)
		}
		if len(body) > fullSize || len(body) < fullSize-512 {
			t.Errorf("%s: %d bytes, want just under %d", path, len(body), fullSize)
		}
		links := map[string]bool{}
		for _, l := range linkPattern.FindAllString(string(body), -1) {
			links[l] = true
		}
		if len(links) < 15 || len(links) > 25 {
			t.Errorf("%s: %d links, want 15 to 25", path, len(links))
		}
		if ctype == jsonType && !json.Valid(body) {
			t.Errorf("%s: invalid JSON", path)
		}
		if ctype == htmlType && !strings.HasSuffix(string(body), "</body></html>\n") {
			t.Errorf("%s: unfinished HTML", path)
		}
	}
}

func TestPageNeverEchoesThePath(t *testing.T) {
	for _, path := range []string{"/sys-portal/<script>zzmarker</script>", "/zzmarker.php", "/actuator/zzmarker", "/.git/zzmarker"} {
		body, _ := page(path, fullSize)
		if bytes.Contains(body, []byte("zzmarker")) || bytes.Contains(body, []byte("<script")) {
			t.Errorf("%s: path reflected", path)
		}
	}
}
