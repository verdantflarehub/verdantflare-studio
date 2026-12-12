package dashboard

import (
	"context"
	"testing"
)

// Core facts revisions are scoped to the reading principal. Another viewer's
// App Center read must not retire open dashboard sessions when the dashboard
// releases themselves are unchanged.
func TestDynamicRevisionIgnoresReaderScopedFactsRevision(t *testing.T) {
	f := newRegisteredFixture(t)
	other := f.registry.Releases[0]
	other.AppID = "other-app"
	releases := []DynamicRelease{{Release: other}}

	f.source.SetDynamic(DynamicSnapshot{Revision: "sha256:facts-read-by-user-a", Releases: releases})
	first := f.source.DynamicRevision()
	r := New(f.source)
	launch := openFixture(t, r, f.actor)

	f.source.SetDynamic(DynamicSnapshot{Revision: "sha256:facts-read-by-user-b", Releases: releases})
	if got := f.source.DynamicRevision(); got != first {
		t.Fatalf("dynamic revision followed reader-scoped facts revision: %q != %q", got, first)
	}
	if _, err := r.Check(context.Background(), f.actor, launch.DashboardSessionID); err != nil {
		t.Fatal("open session retired by another reader's facts", err)
	}

	changed := other
	changed.AppVersion = "9.9.9"
	f.source.SetDynamic(DynamicSnapshot{Revision: "sha256:facts-read-by-user-b", Releases: []DynamicRelease{{Release: changed}}})
	if f.source.DynamicRevision() == first {
		t.Fatal("dynamic revision ignored a changed dashboard release")
	}
}
