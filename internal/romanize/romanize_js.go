//go:build js

package romanize

import "errors"

// The browser preview leaves out the romanizer and its kuromoji dictionary
// (about 20 MB) so the demo downloads quickly. Romanization stays off unless
// the visitor turns it on, and then reports that it is unavailable.
type Engine struct{}

func New() *Engine { return &Engine{} }

func (e *Engine) RomanizeLines(lines []string, language string) ([]string, error) {
	return nil, errors.New("romanization is not available in the website preview")
}
