package migrations

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
)

func TestUpgradeBrowserHTTPPreservesPriorRegistrationEvidence(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()
	if _, e := db.Exec(ctx, `CREATE SCHEMA studio;CREATE TABLE studio.schema_migrations(version integer PRIMARY KEY,name text NOT NULL,checksum text NOT NULL,applied_at timestamptz NOT NULL DEFAULT now())`); e != nil {
		t.Fatal(e)
	}
	names, e := fs.Glob(files, "*.sql")
	if e != nil {
		t.Fatal(e)
	}
	for index, name := range names[:7] {
		data, e := files.ReadFile(name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(ctx, string(data)); e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(ctx, `INSERT INTO studio.schema_migrations(version,name,checksum)VALUES($1,$2,$3)`, index+1, name, fmt.Sprintf("%x", sha256.Sum256(data))); e != nil {
			t.Fatal(e)
		}
	}
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	station, org := id(), id()
	created := time.Now().UTC().Truncate(time.Microsecond)
	expires := created.Add(2 * time.Minute)
	ids := map[string]string{}
	for _, state := range []string{"prepared", "registered", "cancelled"} {
		intent := id()
		ids[state] = intent
		var request *string
		var end *time.Time
		if state == "registered" {
			value := "legacy-fixture-request"
			request = &value
			end = &expires
		}
		if _, e = db.Exec(ctx, `INSERT INTO studio.business_browser_flows(intent_id,station_id,organization_id,provider_ref,context_sha256,browser_hash,state_hash,created_at,expires_at,status,request_ref,request_expires_at)
 VALUES($1,$2,$3,'fixture',repeat('a',64),decode(repeat('aa',32),'hex'),decode(repeat('bb',32),'hex'),$4,$5,$6,$7,$8)`, intent, station, org, created, expires, state, request, end); e != nil {
			t.Fatal(e)
		}
	}
	if e = Apply(ctx, db); e != nil {
		t.Fatal(e)
	}
	if e = Apply(ctx, db); e != nil {
		t.Fatal(e)
	}
	if e = Check(ctx, db); e != nil {
		t.Fatal(e)
	}
	for state, intent := range ids {
		var attempted bool
		var actual string
		if e = db.QueryRow(ctx, `SELECT f.status,r.intent_id IS NOT NULL FROM studio.business_browser_flows f LEFT JOIN studio.business_browser_flow_registrations r USING(intent_id) WHERE f.intent_id=$1`, intent).Scan(&actual, &attempted); e != nil || actual != state || attempted != (state != "prepared") {
			t.Fatal("upgrade lost original status or conservative cleanup evidence", e)
		}
	}
	var targets int
	if e = db.QueryRow(ctx, `SELECT count(*)FROM studio.business_browser_flow_targets`).Scan(&targets); e != nil || targets != 0 {
		t.Fatal("upgrade invented an HTTP target", e)
	}
}
