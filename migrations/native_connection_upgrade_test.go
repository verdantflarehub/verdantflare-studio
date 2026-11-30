package migrations

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
)

func TestNativeUpgradePreservesManagedConnectionAndChecksums(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()
	if _, e := db.Exec(ctx, `CREATE SCHEMA studio;CREATE TABLE studio.schema_migrations(version integer PRIMARY KEY,name text NOT NULL,checksum text NOT NULL,applied_at timestamptz NOT NULL DEFAULT now())`); e != nil {
		t.Fatal(e)
	}
	names, e := fs.Glob(files, "*.sql")
	if e != nil {
		t.Fatal(e)
	}
	for i, name := range names[:12] {
		raw, e := files.ReadFile(name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(ctx, string(raw)); e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(ctx, `INSERT INTO studio.schema_migrations(version,name,checksum) VALUES($1,$2,$3)`, i+1, name, fmt.Sprintf("%x", sha256.Sum256(raw))); e != nil {
			t.Fatal(e)
		}
	}
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	c, station, org, subject, intent := id(), id(), id(), id(), id()
	if _, e = db.Exec(ctx, `INSERT INTO studio.desktop_connections(connection_id,station_id,organization_id,subject_id,device_id,host_product_id,scope_id,environment_ref,intent_id,release_id,manifest_sha256,label) VALUES($1,$2,$3,$4,'old-device','workbuddy','workbuddy-b01-v1','dev',$5,'original-release',repeat('a',64),'Original desktop')`, c, station, org, subject, intent); e != nil {
		t.Fatal(e)
	}
	var before, after string
	query := `SELECT (to_jsonb(c)-'connection_mode'-'native_preparation_id')::text FROM studio.desktop_connections c WHERE connection_id=$1`
	if e = db.QueryRow(ctx, query, c).Scan(&before); e != nil {
		t.Fatal(e)
	}
	if e = Apply(ctx, db); e != nil {
		t.Fatal(e)
	}
	if e = Check(ctx, db); e != nil {
		t.Fatal(e)
	}
	if e = Apply(ctx, db); e != nil {
		t.Fatal(e)
	}
	if e = db.QueryRow(ctx, query, c).Scan(&after); e != nil || before != after {
		t.Fatal("historical managed facts changed", e)
	}
	var mode string
	var prep *string
	if e = db.QueryRow(ctx, `SELECT connection_mode,native_preparation_id::text FROM studio.desktop_connections WHERE connection_id=$1`, c).Scan(&mode, &prep); e != nil || mode != "managed_install" || prep != nil {
		t.Fatal("managed migration invented native binding", e)
	}
	for _, sql := range []string{`UPDATE studio.desktop_connections SET intent_id=NULL,revision=revision+1 WHERE connection_id=$1`, `UPDATE studio.desktop_connections SET connection_mode='native_mcp',revision=revision+1 WHERE connection_id=$1`} {
		if _, e = db.Exec(ctx, sql, c); e == nil {
			t.Fatal("managed invariant bypassed")
		}
	}
}
