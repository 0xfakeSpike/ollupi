package llm

import (
	"fmt"
)

type Limits struct {
	Context  int `json:"context"`
	Output   int `json:"output"` // Zero in the catalog means automatic selection at request time.
	MaxInput int `json:"input,omitempty"`
}

// WithDefaults resolves automatic settings when no service limits are known.
// Keep the historical ceiling for providers that may reject larger requests.
func (l Limits) WithDefaults() Limits {
	if l.Context == 0 {
		l.Context = 128_000
	}
	if l.Output == 0 {
		l.Output = max(1, min(8_192, l.Context/4))
	}
	return l
}

func (l Limits) reserve() int { return min(l.Output, l.Context/4) }

func (l Limits) Input() int {
	room := l.Context - l.reserve()
	if l.MaxInput > 0 {
		return min(room, l.MaxInput)
	}
	return room
}

func (l Limits) Answer(input int) int {
	return min(l.Output, max(l.reserve(), l.Context-input))
}

func (l Limits) Check() error {
	if l.Context <= 0 || l.Output <= 0 {
		return fmt.Errorf("context %d and output %d must be positive", l.Context, l.Output)
	}
	if l.MaxInput < 0 {
		return fmt.Errorf("input %d must not be negative", l.MaxInput)
	}
	return nil
}
