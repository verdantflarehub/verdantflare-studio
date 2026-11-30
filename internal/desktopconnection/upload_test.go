package desktopconnection

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type uploadAuthorityFixture struct {
	mu    sync.Mutex
	err   error
	calls int
	after func()
}

func (f *uploadAuthorityFixture) AuthorizeUploadWrite(_ context.Context, p project.Principal, i UploadIntent, ref *project.ContentRef) error {
	f.mu.Lock()
	f.calls++
	e, after := f.err, f.after
	f.mu.Unlock()
	if after != nil {
		after()
	}
	return e
}
func uploadIntentFixture() UploadIntent {
	return UploadIntent{ProjectID: id(), RevisionID: id(), WriteID: id(), SHA256: strings.Repeat("a", 64), Size: 42}
}
func uploadRefFixture() project.ContentRef {
	return project.ContentRef{StoreID: id(), ArtifactID: id(), VersionID: id()}
}

func TestUploadRequestBindingRecovery(t *testing.T) {
	r, _, _, auth := newUploadFixture(t)
	i := uploadIntentFixture()
	i.RequestSHA256 = strings.Repeat("b", 64)
	u, e := r.Begin(t.Context(), auth(), i)
	if e != nil {
		t.Fatal(e)
	}
	recovered, e := r.ResolveWrite(t.Context(), auth(), i.WriteID)
	if e != nil || recovered.Intent != i || recovered.RegistrationID != u.RegistrationID {
		t.Fatal("fixed descriptor not recovered", e)
	}
	i.RequestSHA256 = strings.Repeat("c", 64)
	if _, e = r.Begin(t.Context(), auth(), i); !errors.Is(e, ErrIdempotency) {
		t.Fatal("changed request rebound", e)
	}
	if _, e = r.consumer.store.pool.Exec(t.Context(), `UPDATE studio.desktop_artifact_uploads SET request_sha256=$2,revision=revision+1,updated_at=clock_timestamp() WHERE registration_id=$1`, u.RegistrationID, i.RequestSHA256); e == nil {
		t.Fatal("immutable descriptor mutated")
	}
}
func newUploadFixture(t *testing.T) (*UploadRegistry, *credentialPrincipal, *uploadAuthorityFixture, func() *CredentialAuthorization) {
	t.Helper()
	s, c := newCredentialStore(t)
	p := credentialResponseFixture(c)
	consumer, e := NewCredentialConsumer(s, credentialCallerFixture{func(context.Context, string, any) ([]byte, error) { return json.Marshal(p) }})
	if e != nil {
		t.Fatal(e)
	}
	authority := &uploadAuthorityFixture{}
	r, e := NewUploadRegistry(consumer, authority)
	if e != nil {
		t.Fatal(e)
	}
	resolve := func() *CredentialAuthorization {
		t.Helper()
		a, e := consumer.Resolve(t.Context(), "credential-fixture", c.ConnectionID, id())
		if e != nil {
			t.Fatal(e)
		}
		return a
	}
	return r, &p, authority, resolve
}

func TestUploadBoundaryInputAndUnmintedAuthorization(t *testing.T) {
	good := uploadIntentFixture()
	if !good.valid() {
		t.Fatal("valid intent rejected")
	}
	for _, change := range []func(*UploadIntent){
		func(i *UploadIntent) { i.ProjectID = "x" }, func(i *UploadIntent) { i.RevisionID = "" },
		func(i *UploadIntent) { i.WriteID = "x" }, func(i *UploadIntent) { i.SHA256 = strings.Repeat("A", 64) },
		func(i *UploadIntent) { i.Size = -1 }, func(i *UploadIntent) { i.Size = 1<<30 + 1 },
	} {
		bad := good
		change(&bad)
		if bad.valid() {
			t.Fatal("bad intent accepted")
		}
	}
	if _, e := NewUploadRegistry(nil, &uploadAuthorityFixture{}); !errors.Is(e, ErrInvalid) {
		t.Fatal(e)
	}
	r := &UploadRegistry{}
	for _, a := range []*CredentialAuthorization{nil, {}, {mappingID: id(), mappingEpoch: 1}} {
		if a != nil && a.mappingID != "" { // valid-shaped but not minted by a consumer
			if e := r.checkDeadline(a); !errors.Is(e, ErrUnauthorized) {
				t.Fatal(e)
			}
		} else if e := r.check(context.Background(), a); !errors.Is(e, ErrUnauthorized) {
			t.Fatal(e)
		}
	}
}

func TestUploadPersistentLifecycleAndCurrentAuthority(t *testing.T) {
	r, _, authority, auth := newUploadFixture(t)
	ctx := t.Context()
	i := uploadIntentFixture()
	ref := uploadRefFixture()
	upload := id()
	u, e := r.Begin(ctx, auth(), i)
	if e != nil || u.State != "preparing" || u.Revision != 1 || u.ContentRef != nil {
		t.Fatal("prepare invented content", e)
	}
	again, e := r.Begin(ctx, auth(), i)
	if e != nil || again.RegistrationID != u.RegistrationID {
		t.Fatal("lost-prepare reconciliation failed", e)
	}
	u, e = r.BindPrepared(ctx, auth(), u.RegistrationID, u.Revision, upload, ref)
	if e != nil || u.State != "prepared" || *u.ContentRef != ref {
		t.Fatal("binding failed", e)
	}
	if again, e = r.BindPrepared(ctx, auth(), u.RegistrationID, u.Revision, upload, ref); e != nil || again.Revision != u.Revision {
		t.Fatal("exact receipt replay changed binding", e)
	}
	if _, e = r.BindPrepared(ctx, auth(), u.RegistrationID, u.Revision, id(), ref); !errors.Is(e, ErrIdempotency) {
		t.Fatal("upload rebound", e)
	}
	if _, e = r.ResolveCompleted(ctx, auth(), ref); !errors.Is(e, ErrForbidden) {
		t.Fatal("prepared became completion proof", e)
	}
	u, e = r.StartUploading(ctx, auth(), u.RegistrationID, u.Revision)
	if e != nil {
		t.Fatal(e)
	}
	u, e = r.StartUploading(ctx, auth(), u.RegistrationID, u.Revision) // same whole object retry
	if e != nil {
		t.Fatal(e)
	}
	u, e = r.Complete(ctx, auth(), u.RegistrationID, u.Revision)
	if e != nil || u.State != "completed" {
		t.Fatal(e)
	}
	if _, e = r.StartUploading(ctx, auth(), u.RegistrationID, u.Revision); !errors.Is(e, ErrForbidden) {
		t.Fatal("terminal upload rewritten", e)
	}
	if _, e = r.ResolveCompleted(ctx, auth(), ref); e != nil {
		t.Fatal(e)
	}
	bad := ref
	bad.StoreID = id()
	if _, e = r.ResolveCompleted(ctx, auth(), bad); !errors.Is(e, ErrForbidden) {
		t.Fatal("wrong triple read", e)
	}
	authority.err = project.ErrForbidden
	if _, e = r.ResolveCompleted(ctx, auth(), ref); !errors.Is(e, ErrForbidden) {
		t.Fatal("cached permission escaped revocation", e)
	}
	if _, e = r.Begin(ctx, auth(), i); !errors.Is(e, ErrForbidden) {
		t.Fatal("idempotent replay bypassed permission", e)
	}
	if authority.calls < 10 {
		t.Fatal("authority was cached")
	}
}

func TestUploadRejectsRetargetMappingAndOwnerSubstitution(t *testing.T) {
	r, p, _, auth := newUploadFixture(t)
	ctx := t.Context()
	i := uploadIntentFixture()
	u, e := r.Begin(ctx, auth(), i)
	if e != nil {
		t.Fatal(e)
	}
	for _, change := range []func(*UploadIntent){func(i *UploadIntent) { i.ProjectID = id() }, func(i *UploadIntent) { i.RevisionID = id() }, func(i *UploadIntent) { i.SHA256 = strings.Repeat("b", 64) }, func(i *UploadIntent) { i.Size++ }} {
		bad := i
		change(&bad)
		if _, e = r.Begin(ctx, auth(), bad); !errors.Is(e, ErrIdempotency) {
			t.Fatal("retarget accepted", e)
		}
	}
	p.MappingEpoch++
	if _, e = r.Begin(ctx, auth(), i); !errors.Is(e, ErrIdempotency) {
		t.Fatal("changed mapping resumed upload", e)
	}
	if _, e = r.BindPrepared(ctx, auth(), u.RegistrationID, u.Revision, id(), uploadRefFixture()); !errors.Is(e, ErrForbidden) {
		t.Fatal("mapping substitution", e)
	}
	p.MappingEpoch--
	ref := uploadRefFixture()
	u, e = r.BindPrepared(ctx, auth(), u.RegistrationID, u.Revision, id(), ref)
	if e != nil {
		t.Fatal(e)
	}
	// A second real connection belongs to another owner in the same organization.
	s := r.consumer.store
	b := s.browser.(*browserFixture)
	b.identity.SubjectID = id()
	c, e := s.Create(ctx, "browser-fixture", id(), CreateRequest{id(), "other-device", "workbuddy", "workbuddy-b01-v1", "dev", "release-1", strings.Repeat("d", 64), "Other"})
	if e != nil {
		t.Fatal(e)
	}
	other := credentialResponseFixture(c)
	consumer, e := NewCredentialConsumer(s, credentialCallerFixture{func(context.Context, string, any) ([]byte, error) { return json.Marshal(other) }})
	if e != nil {
		t.Fatal(e)
	}
	otherRegistry, _ := NewUploadRegistry(consumer, &uploadAuthorityFixture{})
	a, e := consumer.Resolve(ctx, "other-fixture", c.ConnectionID, id())
	if e != nil {
		t.Fatal(e)
	}
	if _, e = otherRegistry.ResolveUpload(ctx, a, u.UploadID); !errors.Is(e, ErrNotFound) {
		t.Fatal("other owner upload exposed", e)
	}
}

func TestUploadConcurrentCASAndLostResponse(t *testing.T) {
	r, _, _, auth := newUploadFixture(t)
	ctx := t.Context()
	i := uploadIntentFixture()
	const count = 6
	var wg sync.WaitGroup
	results := make(chan UploadRegistration, count)
	failures := make(chan error, count)
	for range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			u, e := r.Begin(ctx, auth(), i)
			if e != nil {
				failures <- e
			} else {
				results <- u
			}
		}()
	}
	wg.Wait()
	close(results)
	close(failures)
	for e := range failures {
		t.Fatal(e)
	}
	var u UploadRegistration
	for got := range results {
		if u.RegistrationID != "" && u.RegistrationID != got.RegistrationID {
			t.Fatal("concurrent prepare split")
		}
		u = got
	}
	u, e := r.BindPrepared(ctx, auth(), u.RegistrationID, u.Revision, id(), uploadRefFixture())
	if e != nil {
		t.Fatal(e)
	}
	registration, revision := u.RegistrationID, u.Revision
	errs := make(chan error, count)
	for range count {
		wg.Add(1)
		go func() { defer wg.Done(); _, e := r.StartUploading(ctx, auth(), registration, revision); errs <- e }()
	}
	wg.Wait()
	close(errs)
	success := 0
	for e := range errs {
		if e == nil {
			success++
		} else if !errors.Is(e, ErrRevision) {
			t.Fatal(e)
		}
	}
	if success != 1 {
		t.Fatal("CAS dispatched multiple stale senders", success)
	}
}

func TestUploadConnectionChangeDuringAuthorityAndCanceledRequest(t *testing.T) {
	r, _, authority, auth := newUploadFixture(t)
	ctx := t.Context()
	a := auth()
	i := uploadIntentFixture()
	authority.after = func() {
		s := r.consumer.store
		if _, e := s.Delete(ctx, "browser-fixture", id(), a.binding.ConnectionID, a.binding.Revision); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := r.Begin(ctx, a, i); !errors.Is(e, ErrForbidden) {
		t.Fatal("connection revoked during domain call", e)
	}
	var count int
	if e := r.consumer.store.pool.QueryRow(ctx, `SELECT count(*) FROM studio.desktop_artifact_uploads`).Scan(&count); e != nil || count != 0 {
		t.Fatal("revoked request registered upload", e)
	}
	r, _, _, auth = newUploadFixture(t)
	a = auth()
	a.validUntil = time.Now().Add(-time.Second)
	if _, e := r.Begin(ctx, a, i); !errors.Is(e, ErrUnauthorized) {
		t.Fatal("expired authorization reused", e)
	}
	request, cancel := context.WithCancel(ctx)
	a, e := r.consumer.Resolve(request, "credential-fixture", a.binding.ConnectionID, id())
	if e != nil {
		t.Fatal(e)
	}
	cancel()
	if _, e = r.Begin(ctx, a, i); !errors.Is(e, ErrUnauthorized) {
		t.Fatal("canceled originating request reused", e)
	}
}

func TestUploadResolveRejectsConcurrentStateChange(t *testing.T) {
	r, _, authority, auth := newUploadFixture(t)
	ctx := t.Context()
	u, e := r.Begin(ctx, auth(), uploadIntentFixture())
	if e != nil {
		t.Fatal(e)
	}
	u, e = r.BindPrepared(ctx, auth(), u.RegistrationID, u.Revision, id(), uploadRefFixture())
	if e != nil {
		t.Fatal(e)
	}
	authority.after = func() {
		if _, e := r.consumer.store.pool.Exec(ctx, `UPDATE studio.desktop_artifact_uploads SET state='uploading',revision=revision+1,updated_at=clock_timestamp() WHERE registration_id=$1`, u.RegistrationID); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = r.ResolveUpload(ctx, auth(), u.UploadID); !errors.Is(e, ErrRevision) {
		t.Fatal("binding resolved across a concurrent state change", e)
	}
}

func TestUploadDatabaseGuardsAndRetentionTombstone(t *testing.T) {
	r, _, _, auth := newUploadFixture(t)
	ctx := t.Context()
	a := auth()
	i := uploadIntentFixture()
	u, e := r.Begin(ctx, a, i)
	if e != nil {
		t.Fatal(e)
	}
	db := r.consumer.store.pool
	for _, query := range []string{
		`UPDATE studio.desktop_artifact_uploads SET sha256=repeat('b',64),revision=revision+1 WHERE registration_id=$1`,
		`UPDATE studio.desktop_artifact_uploads SET state='completed',revision=revision+1 WHERE registration_id=$1`,
		`UPDATE studio.desktop_artifact_uploads SET state='expired',revision=revision+1 WHERE registration_id=$1`,
		`DELETE FROM studio.desktop_artifact_uploads WHERE registration_id=$1`,
	} {
		if _, e = db.Exec(ctx, query, u.RegistrationID); e == nil {
			t.Fatal("unguarded database mutation", query)
		}
	}
	if _, e = db.Exec(ctx, `TRUNCATE studio.desktop_artifact_uploads`); e == nil {
		t.Fatal("uncontrolled truncate")
	}
	old := uploadIntentFixture()
	oldID := id()
	// Explicit database fixture: historical preparing row; no clock/guard bypass.
	_, e = db.Exec(ctx, `INSERT INTO studio.desktop_artifact_uploads
 (registration_id,station_id,organization_id,subject_id,connection_id,mapping_id,mapping_epoch,target_kind,target_id,target_revision_id,write_id,sha256,size,created_at,updated_at,expires_at)
 SELECT $1,$2,$3,$4,$5,$6,$7,'project',$8,$9,$10,$11,$12,t,t,t+interval '24 hours' FROM (SELECT clock_timestamp()-interval '2 days' t) clock`, oldID, a.binding.StationID, a.principal.OrganizationID, a.principal.SubjectID, a.binding.ConnectionID, a.mappingID, a.mappingEpoch, old.ProjectID, old.RevisionID, old.WriteID, old.SHA256, old.Size)
	if e != nil {
		t.Fatal(e)
	}
	expired, pruned, e := r.Maintain(ctx, 10)
	if e != nil || expired != 1 || pruned != 0 {
		t.Fatal("expiry maintenance", expired, pruned, e)
	}
	if _, e = r.Begin(ctx, auth(), old); !errors.Is(e, ErrIdempotency) {
		t.Fatal("expired key revived", e)
	}
	terminal := uploadIntentFixture()
	terminalID := id()
	_, e = db.Exec(ctx, `INSERT INTO studio.desktop_artifact_uploads
 (registration_id,station_id,organization_id,subject_id,connection_id,mapping_id,mapping_epoch,target_kind,target_id,target_revision_id,write_id,sha256,size,state,created_at,updated_at,expires_at)
 SELECT $1,$2,$3,$4,$5,$6,$7,'project',$8,$9,$10,$11,$12,'failed',t,t,t+interval '24 hours' FROM (SELECT clock_timestamp()-interval '91 days' t) clock`, terminalID, a.binding.StationID, a.principal.OrganizationID, a.principal.SubjectID, a.binding.ConnectionID, a.mappingID, a.mappingEpoch, terminal.ProjectID, terminal.RevisionID, terminal.WriteID, terminal.SHA256, terminal.Size)
	if e != nil {
		t.Fatal(e)
	}
	expired, pruned, e = r.Maintain(ctx, 10)
	if e != nil || expired != 0 || pruned != 1 {
		t.Fatal("terminal compaction", expired, pruned, e)
	}
	if _, e = r.Begin(ctx, auth(), terminal); !errors.Is(e, ErrIdempotency) {
		t.Fatal("tombstoned key revived", e)
	}
	if _, e = db.Exec(ctx, `DELETE FROM studio.desktop_artifact_upload_tombstones`); e == nil {
		t.Fatal("tombstone deleted")
	}
	if _, e = db.Exec(ctx, `TRUNCATE studio.desktop_artifact_upload_tombstones`); e == nil {
		t.Fatal("tombstone truncated")
	}
}
