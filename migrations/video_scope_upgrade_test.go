package migrations

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
)

func TestVideoScopeUpgradePreservesNativeHistoryAndExactProfiles(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()
	if _, err := db.Exec(ctx, `CREATE SCHEMA studio;CREATE TABLE studio.schema_migrations(version integer PRIMARY KEY,name text NOT NULL,checksum text NOT NULL,applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		t.Fatal(err)
	}
	names, err := fs.Glob(files, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for i, name := range names[:13] {
		raw, err := files.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, string(raw)); err != nil {
			t.Fatal(err)
		}
		if _, err = db.Exec(ctx, `INSERT INTO studio.schema_migrations(version,name,checksum) VALUES($1,$2,$3)`, i+1, name, fmt.Sprintf("%x", sha256.Sum256(raw))); err != nil {
			t.Fatal(err)
		}
	}
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	station, org, prep := id(), id(), id()
	insert := `INSERT INTO studio.desktop_native_preparations(preparation_id,station_id,organization_id,environment_ref,provider_ref,entry_ref,entry_config_sha256,host_product_id,scope_id,device_id,browser_hash,expires_at) VALUES($1,$2,$3,'dev','fixture-provider','workbuddy-default',repeat('a',64),$4,$5,'device-fixture',repeat('b',64),clock_timestamp()+interval '4 minutes')`
	if _, err = db.Exec(ctx, insert, prep, station, org, "workbuddy", "workbuddy-b01-v1"); err != nil {
		t.Fatal(err)
	}
	var before, after string
	query := `SELECT to_jsonb(p)::text FROM studio.desktop_native_preparations p WHERE preparation_id=$1`
	if err = db.QueryRow(ctx, query, prep).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err = db.Exec(ctx, insert, id(), station, org, "workbuddy", "workbuddy-b02-v1"); err == nil {
		t.Fatal("old schema already admitted video")
	}
	if err = Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err = Check(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err = Apply(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err = db.QueryRow(ctx, query, prep).Scan(&after); err != nil || before != after {
		t.Fatal("old native facts rewritten", err)
	}
	video := id()
	if _, err = db.Exec(ctx, insert, video, station, org, "workbuddy", "workbuddy-b02-v1"); err != nil {
		t.Fatal("new exact profile rejected", err)
	}
	for _, values := range [][2]string{{"workbuddy", "admin"}, {"workbuddy", "workbuddy-b04-v1"}, {"codex", "workbuddy-b02-v1"}} {
		if _, err = db.Exec(ctx, insert, id(), station, org, values[0], values[1]); err == nil {
			t.Fatal("uncompiled native profile accepted")
		}
	}
	for _, change := range [][2]string{{prep, "workbuddy-b02-v1"}, {video, "workbuddy-b01-v1"}} {
		if _, err = db.Exec(ctx, `UPDATE studio.desktop_native_preparations SET scope_id=$2,revision=revision+1 WHERE preparation_id=$1`, change[0], change[1]); err == nil {
			t.Fatal("existing native scope became mutable")
		}
	}
}
