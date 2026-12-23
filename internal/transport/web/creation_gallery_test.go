package web

import (
	"context"
	"encoding/json"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"strings"
	"testing"
)

type galleryFixture map[string]map[string]any

func (f galleryFixture) CallVerified(_ context.Context, name string, args map[string]any, p project.Principal, space string) (any, int, error) {
	if name == "image.status" && args["idempotency_key"] != f[name]["idempotency_key"] {
		return nil, 404, notReady
	}
	if name == "image.result" && args["task_id"] != f[name]["task_id"] {
		return nil, 404, notReady
	}
	return map[string]any{"structuredContent": f[name]}, 200, nil
}

func TestGalleryOnlyBoundSuccessfulResult(t *testing.T) {
	id := "01980000-0000-7000-8000-000000000012"
	p := project.Principal{SubjectID: id, OrganizationID: id, RequestID: id}
	hash := strings.Repeat("1", 64)
	g := galleryGrant{Owner: id, Organization: id, Project: id, Key: id + ":" + hash, Medium: "image"}
	tid, aid := "imgtask-1111111111111111", "art-1111111111111111"
	o := map[string]any{"artifact_id": aid, "sha256": hash}
	f := galleryFixture{
		"project.creation_space": {"state": "ready", "project_id": id},
		"image.status":           {"project_id": id, "status": "running", "task_id": tid, "idempotency_key": g.Key},
		"image.result":           {"project_id": id, "task_id": tid, "artifact_id": aid, "sha256": hash, "outputs": []any{o}, "received_count": 1, "prompt": "private", "reference_artifact_ids": []any{"original"}},
	}
	ctx := context.Background()
	if _, err := g.resolve(ctx, f, p); err == nil {
		t.Fatal("running task exposed")
	}
	f["image.status"]["status"] = "completed"
	bound, err := g.resolve(ctx, f, p)
	if err != nil || bound.Task != tid || len(bound.Outputs) != 1 {
		t.Fatal(bound, err)
	}
	raw, _ := json.Marshal(bound)
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "original") {
		t.Fatal("inputs retained")
	}
	for _, key := range []string{"owner", "org", "key", "space", "version", "failed"} {
		wrong, actor := bound, p
		switch key {
		case "owner":
			actor.SubjectID = "01980000-0000-7000-8000-000000000013"
		case "org":
			actor.OrganizationID = "01980000-0000-7000-8000-000000000013"
		case "key":
			wrong.Key += "x"
		case "space":
			wrong.Project = wrong.Owner[:35] + "5"
		case "version":
			o["sha256"] = strings.Repeat("f", 64)
			f["image.result"]["sha256"] = o["sha256"]
		case "failed":
			f["image.status"]["status"] = "failed"
		}
		if _, e := wrong.resolve(ctx, f, actor); e == nil {
			t.Errorf("accepted %s", key)
		}
	}
}
func TestGalleryOutputs(t *testing.T) {
	id := "01980000-0000-7000-8000-000000000012"
	hash := strings.Repeat("a", 64)
	item := map[string]any{"artifact_id": "art_" + strings.Repeat("a", 32), "sha256": hash}
	cases := galleryFixture{
		"speech": {"status": "succeeded", "outputs": []any{map[string]any{"name": "report.json"}, map[string]any{"name": "original.wav", "sha256": hash, "content_ref": map[string]any{"artifact_id": id, "store_id": id, "version_id": id}}}},
		"music":  {"status": "completed", "operation": "music.generate", "artifacts": []any{item}},
		"video":  {"status": "succeeded", "task_id": id, "video_task_id": id, "artifact_id": item["artifact_id"], "media": map[string]any{"sha256": hash}},
	}
	for m, row := range cases {
		out, err := galleryOutputs(m, row)
		if err != nil || len(out) != 1 || out[0].SHA256 != hash {
			t.Error(m, err)
		}
		row["status"] = "failed"
		if _, err = galleryOutputs(m, row); err == nil {
			t.Error("accepted failed " + m)
		}
	}
}
