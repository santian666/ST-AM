//go:build !windows

package fingerprint

import "github.com/egoist/mygo"

func ApplyCDPEmulationAndLoad(wv *mygo.WebView, _ Profile, initialURL string) {
	if wv != nil && initialURL != "" {
		_ = wv.Page().LoadURL(initialURL)
	}
}

func ApplyCDPEmulation(_ *mygo.WebView, _ Profile) {}

func EvalWithUserGesture(wv *mygo.WebView, expression string) {
	if wv != nil && expression != "" {
		_, _ = wv.Page().Eval(expression)
	}
}
