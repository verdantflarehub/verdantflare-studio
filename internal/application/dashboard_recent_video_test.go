package application

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

type recentGateway struct {
	*shotFilmStub
	list *runTestGateway
}

func (g *recentGateway) CallVerified(ctx context.Context, name string, args map[string]any, p project.Principal, scope string) (any, int, error) {
	return g.list.CallVerified(ctx, name, args, p, scope)
}

func TestRecentVideoHint(t *testing.T) {
	_, _, _, stub := contentFixture(t)
	pid, rev := stub.input.Access.ProjectID, stub.input.Access.RevisionID
	p := project.Principal{SubjectID: pid, OrganizationID: stub.version.OrganizationID, RequestID: rev}
	const a = "vec-20261228000000-0001"
	const b = "vec-20261229000000-0002"
	stub.version.Source = project.Source{Kind: "task_output", ServiceID: "video", ProjectID: pid, RunID: b}
	stub.version.MIME = "video/mp4"
	request := []byte(`{"project_id":"` + pid + `"}`)
	source := []byte(`{"project_id":"` + pid + `","revision_id":"` + rev + `","head_revision_id":"` + rev + `","manifest":{"category":"ai_short_drama","run_refs":[{"service_id":"video","run_id":"` + b + `"},{"service_id":"video","run_id":"` + a + `"}]}}`)
	row := func(id, status string, start, end int) map[string]any {
		return map[string]any{"project_id": pid, "task_id": id, "video_task_id": id, "status": status, "created_at": time.Unix(int64(start), 0).UTC(), "updated_at": time.Unix(int64(end), 0).UTC(), "private_input": "hidden"}
	}
	older, newer := row(a, "succeeded", 1, 3), row(b, "succeeded", 4, 6)
	rows := []map[string]any{newer, older}
	g := &recentGateway{list: &runTestGateway{call: func(name string, args map[string]any, actor project.Principal, scope string) any {
		if actor != p || name != "video.list" || scope != pid || args["project_id"] != pid || args["view"] != "tasks" || args["limit"] != 50 {
			t.Fatal("unscoped request")
		}
		offset := args["offset"].(int)
		return map[string]any{"total": len(rows), "limit": 50, "offset": offset, "tasks": rows[offset:min(len(rows), offset+50)]}
	}}, shotFilmStub: &shotFilmStub{"", &videoStub{contentGatewayStub: stub, comfyTask: b}, rev, true}}
	check := func(want bool) {
		t.Helper()
		out := withRecentVideo(t.Context(), g, p, request, source)
		if !want {
			if !bytes.Equal(out, source) {
				t.Fatal("changed response without decisive evidence")
			}
			return
		}
		var got map[string]json.RawMessage
		if json.Unmarshal(out, &got) != nil || string(got["latest_video_run_id"]) != `"`+b+`"` {
			t.Fatal("wrong task")
		}
		delete(got, "latest_video_run_id")
		var orig map[string]json.RawMessage
		json.Unmarshal(source, &orig)
		if !reflect.DeepEqual(got, orig) {
			t.Fatal("leaked producer fields or changed project")
		}
	}
	check(true)
	if stub.calls != 1 {
		t.Fatal("wrong receipt count")
	}
	rows = []map[string]any{older, newer}
	check(true)
	rows = []map[string]any{newer}
	check(false)
	rows = []map[string]any{older, newer, newer}
	check(false)
	rows = []map[string]any{newer, row(a, "succeeded", 1, 4)}
	check(false)
	rows = []map[string]any{row(a, "succeeded", 1, 8), newer}
	check(false)
	rows = []map[string]any{newer, row(a, "failed", 5, 8)}
	check(true)
	rows = []map[string]any{newer, row(a, "running", 5, 8)}
	check(true)
	rows = []map[string]any{newer, row(a, "unknown", 5, 8)}
	check(false)
	rows = []map[string]any{newer, older}
	older["project_id"] = rev
	check(false)
	older["project_id"] = pid
	for i := 0; i < 50; i++ {
		rows = append(rows, row(fmt.Sprint(i), "succeeded", 10, 11))
	}
	rows[1], rows[51] = rows[51], rows[1]
	check(true)
	rows[50]["video_task_id"] = b
	check(false)
	rows[50]["video_task_id"] = rows[50]["task_id"]
	stub.version.MIME = "image/png"
	check(false)
	stub.version.MIME = "video/mp4"
	stub.version.Source.ProjectID = rev
	check(false)
	stub.version.Source.ProjectID = pid
	calls := g.list.calls.Load()
	request = []byte(`{"project_id":"` + pid + `","revision_id":"` + rev + `"}`)
	check(false)
	request = []byte(`{"project_id":"` + rev + `"}`)
	check(false)
	request = []byte(`{"project_id":"` + pid + `"}`)
	source = bytes.ReplaceAll(source, []byte(a), []byte(b))
	check(false)
	if calls != g.list.calls.Load() {
		t.Fatal("unnecessary list read")
	}
}
