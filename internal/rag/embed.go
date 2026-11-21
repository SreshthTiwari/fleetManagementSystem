// Package rag implements retrieval for the operations assistant: chunking,
// embedding, a pgvector store and hybrid (vector + full-text) search.
package rag

import (
	"hash/fnv"
	"math"
	"strings"
	"unicode"
)

// Dim is the embedding dimensionality (matches the vector(384) column).
const Dim = 384

// Embedder turns text into a unit-length vector.
type Embedder interface {
	Embed(text string) []float32
}

// HashEmbedder is a deterministic, dependency-free embedder: signed feature
// hashing of stemmed unigrams and bigrams with sublinear term frequency,
// L2-normalised. It is a lexical embedding: it matches on shared vocabulary
// rather than on learned semantics, which is why Search combines it with
// full-text ranking. The Embedder interface lets a neural model replace it
// without touching the store or the tools (see docs/adr/0006-rag.md).
type HashEmbedder struct{}

var stop = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`a an the and or but if then of on in at to for from by with without is are was were be been being it its this that these those as not no do does did has have had can could should would will may might must we you they he she i our your their there here what which who how when where why than too very just also into over under about after before during while up down out off per via vs`) {
		m[w] = true
	}
	return m
}()

// Tokens splits text into stemmed lowercase terms. Identifiers such as
// "motor_overheat" yield both the whole identifier and its parts, so a query
// for "overheating motor" still reaches them.
func Tokens(s string) []string {
	var out []string
	var cur strings.Builder
	flush := func() {
		if cur.Len() == 0 {
			return
		}
		w := cur.String()
		cur.Reset()
		if strings.Contains(w, "_") {
			out = append(out, stem(w))
			for _, p := range strings.Split(w, "_") {
				if p != "" && !stop[p] {
					out = append(out, stem(p))
				}
			}
			return
		}
		if !stop[w] && len(w) > 1 {
			out = append(out, stem(w))
		}
	}
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' {
			cur.WriteRune(r)
		} else {
			flush()
		}
	}
	flush()
	return out
}

func stem(w string) string {
	for _, suf := range []string{"ations", "ation", "ingly", "ings", "ing", "edly", "ed", "ies", "es", "ly", "s"} {
		if len(w) > len(suf)+3 && strings.HasSuffix(w, suf) {
			w = strings.TrimSuffix(w, suf)
			if suf == "ies" {
				w += "y"
			}
			break
		}
	}
	return w
}

func hash64(s string) uint64 {
	h := fnv.New64a()
	h.Write([]byte(s))
	return h.Sum64()
}

func (HashEmbedder) Embed(text string) []float32 {
	toks := Tokens(text)
	tf := map[string]float64{}
	for i, t := range toks {
		tf[t]++
		if i > 0 {
			tf[toks[i-1]+" "+t] += 0.5
		}
	}
	v := make([]float32, Dim)
	for term, c := range tf {
		h := hash64(term)
		w := float32(1 + math.Log(c))
		if h>>63 == 1 {
			w = -w
		}
		v[h%Dim] += w
	}
	var n float64
	for _, x := range v {
		n += float64(x) * float64(x)
	}
	if n == 0 {
		return v
	}
	inv := float32(1 / math.Sqrt(n))
	for i := range v {
		v[i] *= inv
	}
	return v
}

// Cosine similarity of two unit vectors.
func Cosine(a, b []float32) float64 {
	var s float64
	for i := range a {
		s += float64(a[i]) * float64(b[i])
	}
	return s
}
