package agent

import (
	"os"
	"strconv"
	"time"
)

// FromEnv builds the model client from the environment. LLM_PROVIDER selects
// "anthropic" or "gemini"; when unset, whichever API key is present is used
// (ANTHROPIC_API_KEY first). ASSISTANT_MODEL overrides the default model.
// ok is false when no key is configured.
func FromEnv() (llm LLM, provider, model string, ok bool) {
	provider = os.Getenv("LLM_PROVIDER")
	ak, gk := os.Getenv("ANTHROPIC_API_KEY"), os.Getenv("GEMINI_API_KEY")
	if provider == "" {
		switch {
		case ak != "":
			provider = "anthropic"
		case gk != "":
			provider = "gemini"
		}
	}
	model = os.Getenv("ASSISTANT_MODEL")
	switch provider {
	case "anthropic":
		if ak == "" {
			return nil, provider, "", false
		}
		if model == "" {
			model = "claude-sonnet-5-5"
		}
		return NewAnthropic(ak, model), provider, model, true
	case "gemini":
		if gk == "" {
			return nil, provider, "", false
		}
		if model == "" {
			model = "gemini-3.5-flash-lite"
		}
		g := NewGemini(gk, model)
		if ms, err := strconv.Atoi(os.Getenv("GEMINI_MIN_INTERVAL_MS")); err == nil {
			g.MinInterval = time.Duration(ms) * time.Millisecond
		}
		return g, provider, model, true
	}
	return nil, provider, "", false
}
