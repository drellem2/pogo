package pi

import "time"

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
	preflightCache = map[string]preflightVerdict{}
	preflightMu.Unlock()
}

// SetPreflightTimeoutsForTest shortens the preflight bound and the timed-out
// verdict's lifetime, returning a function that restores both.
func SetPreflightTimeoutsForTest(timeout, ttl time.Duration) (restore func()) {
	oldT, oldTTL := preflightTimeout, preflightTimeoutTTL
	preflightTimeout, preflightTimeoutTTL = timeout, ttl
	return func() { preflightTimeout, preflightTimeoutTTL = oldT, oldTTL }
}

// PreflightRunsForTest reports how many preflights have actually run.
func PreflightRunsForTest() int64 { return preflightRuns.Load() }

// ExpireTimedOutPreflightsForTest ages every expiring (timed-out) verdict past
// its TTL, leaving definite verdicts alone, so a test can check expiry without
// racing a wall-clock TTL on a loaded host.
func ExpireTimedOutPreflightsForTest() {
	preflightMu.Lock()
	defer preflightMu.Unlock()
	for k, v := range preflightCache {
		if !v.expires.IsZero() {
			v.expires = time.Now().Add(-time.Second)
			preflightCache[k] = v
		}
	}
}
