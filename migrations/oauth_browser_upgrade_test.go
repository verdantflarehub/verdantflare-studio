package migrations

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
)

func TestUpgradeOAuthBrowserPreservesVersionEightState(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()
	if _, e := db.Exec(ctx, `CREATE SCHEMA studio;CREATE TABLE studio.schema_migrations(version integer PRIMARY KEY,name text NOT NULL,checksum text NOT NULL,applied_at timestamptz NOT NULL DEFAULT now())`); e != nil {
		t.Fatal(e)
	}
	names, e := fs.Glob(files, "*.sql")
	if e != nil {
		t.Fatal(e)
	}
	for index, name := range names[:8] {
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
	station, id := uuid.Must(uuid.NewV7()).String(), uuid.Must(uuid.NewV7()).String()
	if _, e = db.Exec(ctx, `INSERT INTO studio.business_browser_csrf(csrf_id,station_id,browser_hash,proof_hash,created_at,expires_at)
 VALUES($1,$2,decode(repeat('aa',32),'hex'),decode(repeat('bb',32),'hex'),clock_timestamp(),clock_timestamp()+interval '4 minutes');`, id, station); e != nil {
		t.Fatal(e)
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
	var existing, newRequests, versions int
	if e = db.QueryRow(ctx, `SELECT (SELECT count(*) FROM studio.business_browser_csrf WHERE csrf_id=$1 AND station_id=$2),(SELECT count(*) FROM studio.oauth_browser_requests),(SELECT count(*) FROM studio.schema_migrations)`, id, station).Scan(&existing, &newRequests, &versions); e != nil || existing != 1 || newRequests != 0 || versions != Version {
		t.Fatal("upgrade replaced old browser state or invented OAuth requests", e)
	}
}
