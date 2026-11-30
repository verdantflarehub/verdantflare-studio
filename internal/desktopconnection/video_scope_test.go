package desktopconnection

import (
	"testing"
)

func TestNativeVideoProfileCreationAndOriginalTargetBinding(t *testing.T) {
	testNativeMediaProfile(t, WorkBuddyVideoScope)
}

func TestNativeAudioProfileCreationAndOriginalTargetBinding(t *testing.T) {
	testNativeMediaProfile(t, WorkBuddyMediaScope)
}

func testNativeMediaProfile(t *testing.T, scope string) {
	n, a, p, secret := nativeFixtureScope(t, scope)
	key := id()
	c, _, err := n.Create(t.Context(), "fixture-browser", key, p.PreparationID, secret)
	if err != nil || c.ScopeID != scope || c.ConnectionMode != NativeMCP || c.ReleaseID != "" {
		t.Fatal("native video profile did not use original connection flow", err)
	}
	replay, hit, err := n.Create(t.Context(), "fixture-browser", key, p.PreparationID, secret)
	if err != nil || !hit || replay.ConnectionID != c.ConnectionID || replay.ScopeID != scope {
		t.Fatal("original replay lost profile", err)
	}
	a.target.ScopeID = WorkBuddyImageScope
	if _, _, err := n.Create(t.Context(), "fixture-browser", key, p.PreparationID, secret); err == nil {
		t.Fatal("changed native target upgraded/downgraded existing connection")
	}
	current, err := n.store.CurrentContext(t.Context(), c.ConnectionID)
	if err != nil || current.ScopeID != scope {
		t.Fatal("failed replay changed persistent scope", err)
	}
}
