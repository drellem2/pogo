package pi

// SetExtensionSourceForTest substitutes the extension text pogod renders and
// clears the preflight cache, so a live test can spawn pi with a drifted or
// broken extension. It returns a function that restores both.
func SetExtensionSourceForTest(src string) (restore func()) {
	old := extensionSource
	extensionSource = src
	ResetPreflightCacheForTest()
	return func() {
		extensionSource = old
		ResetPreflightCacheForTest()
	}
}

// ResetPreflightCacheForTest forgets every cached preflight verdict.
func ResetPreflightCacheForTest() {
	preflightMu.Lock()
	preflightCache = map[string]error{}
	preflightMu.Unlock()
}
