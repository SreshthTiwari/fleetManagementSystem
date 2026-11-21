package rag

import (
	"fmt"
	"strings"
)

// Chunk is one retrievable passage.
type Chunk struct {
	ID      string
	Source  string
	Kind    string
	Title   string
	Content string
}

const maxChunkChars = 1100

// ChunkMarkdown splits a markdown document on level-2 headings, subdividing
// long sections on paragraph boundaries. Every chunk repeats the document
// title and section heading so it is self-contained when retrieved alone.
func ChunkMarkdown(source, kind, md string) []Chunk {
	lines := strings.Split(md, "\n")
	title := source
	for _, l := range lines {
		if strings.HasPrefix(l, "# ") {
			title = strings.TrimSpace(strings.TrimPrefix(l, "# "))
			break
		}
	}
	type section struct{ heading, body string }
	var secs []section
	cur := section{heading: "Overview"}
	var body []string
	flush := func() {
		if t := strings.TrimSpace(strings.Join(body, "\n")); t != "" {
			cur.body = t
			secs = append(secs, cur)
		}
		body = nil
	}
	for _, l := range lines {
		switch {
		case strings.HasPrefix(l, "# "):
		case strings.HasPrefix(l, "## "):
			flush()
			cur = section{heading: strings.TrimSpace(strings.TrimPrefix(l, "## "))}
		default:
			body = append(body, l)
		}
	}
	flush()

	var out []Chunk
	n := 0
	emit := func(heading, text string) {
		out = append(out, Chunk{
			ID: fmt.Sprintf("kb:%s#%d", source, n), Source: source, Kind: kind, Title: title,
			Content: title + " — " + heading + "\n" + text,
		})
		n++
	}
	for _, s := range secs {
		if len(s.body) <= maxChunkChars {
			emit(s.heading, s.body)
			continue
		}
		var acc []string
		size := 0
		for _, p := range strings.Split(s.body, "\n\n") {
			if size+len(p) > maxChunkChars && len(acc) > 0 {
				emit(s.heading, strings.Join(acc, "\n\n"))
				acc, size = nil, 0
			}
			acc = append(acc, p)
			size += len(p)
		}
		if len(acc) > 0 {
			emit(s.heading, strings.Join(acc, "\n\n"))
		}
	}
	return out
}
