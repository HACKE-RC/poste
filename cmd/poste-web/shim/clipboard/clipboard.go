// Package clipboard stands in for github.com/atotto/clipboard in the browser
// demo, which has no system clipboard to reach.
package clipboard

import "errors"

var Unsupported = true

func ReadAll() (string, error) { return "", errors.New("no clipboard in the browser demo") }
func WriteAll(string) error    { return errors.New("no clipboard in the browser demo") }
