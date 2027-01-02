package main

import (
	_ "embed"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"strings"
)

// words.txt holds every word a decoy page is made of, in "# name" sections.
//
//go:embed words.txt
var wordsFile string

var words = parseWords(wordsFile)

func parseWords(text string) map[string][]string {
	out := map[string][]string{}
	section := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if name, ok := strings.CutPrefix(line, "# "); ok {
			section = name
		} else if line != "" {
			out[section] = append(out[section], line)
		}
	}
	return out
}

const (
	htmlType = "text/html; charset=utf-8"
	jsonType = "application/json"
	textType = "text/plain; charset=utf-8"

	maxLinks = 25
)

// contentType picks the shape a scanner expects at path.
func contentType(path string) string {
	path = strings.ToLower(path)
	switch {
	case strings.HasPrefix(path, "/actuator"), strings.HasSuffix(path, ".json"), strings.HasSuffix(path, "-api"):
		return jsonType
	case strings.HasPrefix(path, "/.env"), strings.HasPrefix(path, "/.git"), strings.HasSuffix(path, ".sql"), strings.HasSuffix(path, "-files"):
		return textType
	}
	return htmlType
}

// page writes the decoy for path: the same bytes every time, at most size of
// them, with links deeper into /sys-portal/ spread over the whole body. The
// path only seeds the generator and picks the shape; it never appears in the
// output, because these pages are served on the real apps' origins.
func page(path string, size int) (body []byte, ctype string) {
	h := fnv.New64a()
	h.Write([]byte(path))
	g := &generator{rand.New(rand.NewPCG(h.Sum64(), 0x7a5))}
	ctype = contentType(path)

	var head, tail string
	var item func(link string) string
	switch ctype {
	case jsonType:
		head = fmt.Sprintf("{\"status\":\"ok\",\"node\":\"%s-%d\",\"items\":[\n", g.pick("nouns"), g.IntN(90)+10)
		tail = fmt.Sprintf("{\"id\":%d,\"state\":\"end\"}\n]}\n", g.IntN(90000)+10000)
		item = g.jsonItem
	case textType:
		head = fmt.Sprintf("# %s %s, generated nightly\n", g.pick("adjectives"), g.pick("nouns"))
		tail = "# end\n"
		item = g.textItem
	default:
		title := g.pick("adjectives") + " " + g.pick("nouns")
		head = "<!doctype html>\n<html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"robots\" content=\"noindex,nofollow\"><title>" +
			title + "</title></head>\n<body><h1>" + title + "</h1>\n"
		tail = "</body></html>\n"
		item = g.htmlItem
	}

	var b strings.Builder
	b.Grow(size)
	b.WriteString(head)
	links := maxLinks - g.IntN(11) // 15 to 25
	for placed := 0; ; {
		link := ""
		if placed < links && b.Len() >= placed*size/(links+1) {
			link = g.link()
			placed++
		}
		next := item(link)
		if b.Len()+len(next)+len(tail) > size {
			break
		}
		b.WriteString(next)
	}
	b.WriteString(tail)
	return []byte(b.String()), ctype
}

type generator struct{ *rand.Rand }

func (g *generator) pick(section string) string {
	list := words[section]
	return list[g.IntN(len(list))]
}

func (g *generator) link() string {
	return fmt.Sprintf("/sys-portal/%08x/%s", g.Uint32(), g.pick("slugs"))
}

func (g *generator) sentence() string {
	return fmt.Sprintf("The %s %s %s the %s %s.",
		g.pick("adjectives"), g.pick("nouns"), g.pick("verbs"), g.pick("adjectives"), g.pick("nouns"))
}

func (g *generator) htmlItem(link string) string {
	text := "<p>" + g.sentence() + " " + g.sentence()
	if link != "" {
		text += fmt.Sprintf(" See <a href=\"%s\">%s</a>.", link, link[strings.LastIndex(link, "/")+1:])
	}
	return text + "</p>\n"
}

func (g *generator) jsonItem(link string) string {
	out := fmt.Sprintf("{\"id\":%d,\"name\":\"%s-%s\",\"state\":\"%s\"",
		g.IntN(90000)+10000, g.pick("nouns"), g.pick("nouns"), g.pick("adjectives"))
	if link != "" {
		out += fmt.Sprintf(",\"href\":\"%s\"", link)
	}
	return out + "},\n"
}

func (g *generator) textItem(link string) string {
	if link != "" {
		return "# moved to " + link + "\n"
	}
	return fmt.Sprintf("%s_%s_%d=%s-%08x\n", strings.ToUpper(g.pick("nouns")), strings.ToUpper(g.pick("nouns")),
		g.IntN(90)+10, g.pick("nouns"), g.Uint32())
}
