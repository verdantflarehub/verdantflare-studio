package migrations

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
)

func TestUpgradeUploadRegistryPreservesVersionTenConnections(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()
	if _, e := db.Exec(ctx, `CREATE SCHEMA studio;CREATE TABLE studio.schema_migrations(version integer PRIMARY KEY,name text NOT NULL,checksum text NOT NULL,applied_at timestamptz NOT NULL DEFAULT now())`); e != nil {
		t.Fatal(e)
	}
	names, e := fs.Glob(files, "*.sql")
	if e != nil {
		t.Fatal(e)
	}
	for index, name := range names[:10] {
		data, e := files.ReadFile(name)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(ctx, string(data)); e != nil {
			t.Fatal(e)
		}
		if _, e = db.Exec(ctx, `INSERT INTO studio.schema_migrations(version,name,checksum) VALUES($1,$2,$3)`, index+1, name, fmt.Sprintf("%x", sha256.Sum256(data))); e != nil {
			t.Fatal(e)
		}
	}
	newID := func() string { return uuid.Must(uuid.NewV7()).String() }
	connection, station, organization, subject := newID(), newID(), newID(), newID()
	if _, e = db.Exec(ctx, `INSERT INTO studio.desktop_connections(connection_id,station_id,organization_id,subject_id,device_id,host_product_id,scope_id,environment_ref,intent_id,release_id,manifest_sha256,label)
 VALUES($1,$2,$3,$4,'device-fixture','workbuddy','workbuddy-b01-v1','dev',$5,'release-1',repeat('a',64),'Desktop')`, connection, station, organization, subject, newID()); e != nil {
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
	var connections, batches, observations, uploads, tombstones, versions int
	if e = db.QueryRow(ctx, `SELECT (SELECT count(*) FROM studio.desktop_connections WHERE connection_id=$1 AND revision=1 AND config_sha256 IS NULL),(SELECT count(*) FROM studio.desktop_verifications),(SELECT count(*) FROM studio.desktop_observations),(SELECT count(*) FROM studio.desktop_artifact_uploads),(SELECT count(*) FROM studio.desktop_artifact_upload_tombstones),(SELECT count(*) FROM studio.schema_migrations)`, connection).Scan(&connections, &batches, &observations, &uploads, &tombstones, &versions); e != nil || connections != 1 || batches != 0 || observations != 0 || uploads != 0 || tombstones != 0 || versions != Version {
		t.Fatal("upgrade changed old connection or invented upload evidence", e)
	}
}
