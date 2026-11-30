package migrations

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"testing"

	"github.com/google/uuid"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
)

func TestUpgradeUploadRequestPreservesHistoricalFacts(t *testing.T) {
	db := testdb.New(t)
	ctx := t.Context()
	if _, e := db.Exec(ctx, `CREATE SCHEMA studio;CREATE TABLE studio.schema_migrations(version integer PRIMARY KEY,name text NOT NULL,checksum text NOT NULL,applied_at timestamptz NOT NULL DEFAULT now())`); e != nil {
		t.Fatal(e)
	}
	names, e := fs.Glob(files, "*.sql")
	if e != nil {
		t.Fatal(e)
	}
	for index, name := range names[:11] {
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
	id := func() string { return uuid.Must(uuid.NewV7()).String() }
	connection, station, org, subject, registration := id(), id(), id(), id(), id()
	if _, e = db.Exec(ctx, `INSERT INTO studio.desktop_connections(connection_id,station_id,organization_id,subject_id,device_id,host_product_id,scope_id,environment_ref,intent_id,release_id,manifest_sha256,label)
 VALUES($1,$2,$3,$4,'device-fixture','workbuddy','workbuddy-b01-v1','dev',$5,'release-1',repeat('a',64),'Desktop')`, connection, station, org, subject, id()); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Exec(ctx, `INSERT INTO studio.desktop_artifact_uploads(registration_id,station_id,organization_id,subject_id,connection_id,mapping_id,mapping_epoch,target_kind,target_id,target_revision_id,write_id,sha256,size,created_at,updated_at,expires_at)
 SELECT $1,$2,$3,$4,$5,$6,1,'project',$7,$8,$9,repeat('a',64),42,t,t,t+interval '24 hours' FROM (SELECT clock_timestamp() t) clock`, registration, station, org, subject, connection, id(), id(), id(), id()); e != nil {
		t.Fatal(e)
	}
	if e = Apply(ctx, db); e != nil {
		t.Fatal(e)
	}
	if e = Check(ctx, db); e != nil {
		t.Fatal(e)
	}
	var digest, state string
	var revision int64
	if e = db.QueryRow(ctx, `SELECT request_sha256,state,revision FROM studio.desktop_artifact_uploads WHERE registration_id=$1`, registration).Scan(&digest, &state, &revision); e != nil || digest != "" || state != "preparing" || revision != 1 {
		t.Fatal("upgrade invented original request or changed upload", e)
	}
	if _, e = db.Exec(ctx, `UPDATE studio.desktop_artifact_uploads SET request_sha256=repeat('b',64),revision=revision+1,updated_at=clock_timestamp() WHERE registration_id=$1`, registration); e == nil {
		t.Fatal("historical request descriptor overwritten")
	}
}
