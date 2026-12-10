package routing

import "sync"

// OnceScriptRemoval coordinates document-created script registration with the
// first successful navigation completion. Either callback may arrive first.
type OnceScriptRemoval struct {
	mu                  sync.Mutex
	scriptID            string
	registered          bool
	navigationSucceeded bool
	removalPending      bool
	removed             bool
}

// Register records WebView2's script id and claims removal if a successful
// navigation has already completed.
func (s *OnceScriptRemoval) Register(scriptID string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if scriptID == "" {
		return "", false
	}
	s.scriptID = scriptID
	s.registered = true
	return s.claimRemoval()
}

// NavigationCompleted records a successful navigation and claims removal if
// script registration has also completed.
func (s *OnceScriptRemoval) NavigationCompleted(success bool) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if success {
		s.navigationSucceeded = true
	}
	return s.claimRemoval()
}

// RemovalResult completes a claimed removal, allowing a subsequent successful
// navigation to retry if the COM call failed.
func (s *OnceScriptRemoval) RemovalResult(success bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.removalPending = false
	if success {
		s.removed = true
	}
}

func (s *OnceScriptRemoval) claimRemoval() (string, bool) {
	if !s.registered || !s.navigationSucceeded || s.removalPending || s.removed {
		return "", false
	}
	s.removalPending = true
	return s.scriptID, true
}

// NavigationAllowed decides whether a navigation callback permits the URI.
// A missing callback allows navigation; a callback panic cancels it.
func NavigationAllowed(uri string, callback func(string) bool) (allowed bool) {
	if callback == nil {
		return true
	}
	defer func() {
		if recover() != nil {
			allowed = false
		}
	}()
	return callback(uri)
}

// NewWindowHandled decides whether a new-window callback handles the URI.
// A missing callback preserves the WebView2 default (unhandled), while a
// callback panic fails closed (handled) so WebView2 does not spawn an unvetted window.
func NewWindowHandled(uri string, userInitiated bool, callback func(string, bool) bool) (handled bool) {
	if callback == nil {
		return false
	}
	defer func() {
		if recover() != nil {
			handled = true
		}
	}()
	return callback(uri, userInitiated)
}
