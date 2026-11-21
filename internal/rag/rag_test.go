package rag

import (
	"math"
	"strings"
	"testing"
)

func TestEmbeddingIsDeterministicAndUnitLength(t *testing.T) {
	e := HashEmbedder{}
	a, b := e.Embed("motor overheating on a trip"), e.Embed("motor overheating on a trip")
	var n float64
	for i := range a {
		if a[i] != b[i] {
			t.Fatal("not deterministic")
		}
		n += float64(a[i]) * float64(a[i])
	}
	if math.Abs(n-1) > 1e-5 {
		t.Fatalf("norm^2 = %v", n)
	}
	if len(a) != Dim {
		t.Fatal("wrong dim")
	}
}

func TestSimilarityOrdering(t *testing.T) {
	e := HashEmbedder{}
	q := e.Embed("battery drains faster than expected")
	near := e.Embed("abnormal battery drain faster than the model expects")
	far := e.Embed("street closure blocked the lane for several vehicles")
	if Cosine(q, near) <= Cosine(q, far) {
		t.Fatalf("near=%v far=%v", Cosine(q, near), Cosine(q, far))
	}
}

func TestEmptyTextEmbedsToZero(t *testing.T) {
	v := HashEmbedder{}.Embed("the of and")
	for _, x := range v {
		if x != 0 {
			t.Fatal("stopword-only text should be the zero vector")
		}
	}
}

func TestTokensKeepIdentifiersAndParts(t *testing.T) {
	got := strings.Join(Tokens("Raised motor_overheat incident"), ",")
	for _, want := range []string{"motor_overheat", "motor", "overheat"} {
		if !strings.Contains(got, want) {
			t.Fatalf("%q missing from %q", want, got)
		}
	}
	// Stemming conflates inflections.
	a, b := Tokens("overheating"), Tokens("overheat")
	if a[0] != b[0] {
		t.Fatalf("%v vs %v", a, b)
	}
}

func TestChunkMarkdown(t *testing.T) {
	md := "# Title here\n\nintro text\n\n## First\nalpha\n\n## Second\n" + strings.Repeat("para para para.\n\n", 120)
	cs := ChunkMarkdown("doc", "runbook", md)
	if len(cs) < 3 {
		t.Fatalf("got %d chunks", len(cs))
	}
	seen := map[string]bool{}
	for _, c := range cs {
		if seen[c.ID] {
			t.Fatalf("duplicate id %s", c.ID)
		}
		seen[c.ID] = true
		if !strings.HasPrefix(c.Content, "Title here — ") {
			t.Fatalf("chunk lacks title context: %q", c.Content[:30])
		}
		if len(c.Content) > maxChunkChars+200 {
			t.Fatalf("chunk too large: %d", len(c.Content))
		}
	}
	if cs[0].ID != "kb:doc#0" {
		t.Fatal(cs[0].ID)
	}
}

func TestOrQuery(t *testing.T) {
	q := orQuery("Why is the vehicle's battery draining?! battery")
	if strings.Count(q, "batteri") > 1 || strings.Count(q, "battery") > 1 || !strings.Contains(q, " | ") {
		t.Fatalf("%q", q)
	}
	if strings.ContainsAny(q, ";&!()") {
		t.Fatalf("unsanitised: %q", q)
	}
	if orQuery("the of and") != "" {
		t.Fatal("stopword-only query should be empty")
	}
}
