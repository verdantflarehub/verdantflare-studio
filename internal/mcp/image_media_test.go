package mcp

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

func fixedImageRegistration(t *testing.T) ServiceRegistration {
	t.Helper()
	r := desktopImageRegistration(t)
	raw, err := os.ReadFile("testdata/image-tools-fixed.json")
	var snapshot struct {
		Tools []ToolDefinition `json:"tools"`
	}
	if err != nil || json.Unmarshal(raw, &snapshot) != nil {
		t.Fatal("fixed Image directory")
	}
	r.Version = "v0.3.17"
	r.Tools = snapshot.Tools
	return r
}

func TestImageMigrationPins(t *testing.T) {
	old, current := desktopImageRegistration(t), fixedImageRegistration(t)
	_, oldSHA, _ := imageDefinitions(old)
	_, sha, err := imageDefinitions(current)
	if err != nil || oldSHA == sha {
		t.Fatal(err)
	}
	old.Tools = append(old.Tools, old.Tools[0])
	if _, _, err := imageDefinitions(old); err == nil {
		t.Fatal("duplicate pin")
	}
	mixed := desktopImageRegistration(t)
	for i, tool := range mixed.Tools {
		if tool.Name == "image.import_chunk" {
			mixed.Tools = append(mixed.Tools[:i], mixed.Tools[i+1:]...)
			break
		}
	}
	if _, _, err := imageDefinitions(mixed); err == nil {
		t.Fatal("mixed pin")
	}
	fixed := "vfa1_" + desktopArtifactID()
	p := project.Principal{SubjectID: desktopArtifactID(), OrganizationID: desktopArtifactID(), RequestID: desktopArtifactID()}
	pid := desktopArtifactID()
	for _, r := range []ServiceRegistration{desktopImageRegistration(t), current} {
		g := NewGatewayWithClient(nil)
		g.services["image"] = r
		_, digest, _ := imageDefinitions(r)
		d, err := NewDesktopImage(g, &desktopconnection.CredentialConsumer{}, DesktopImagePolicy{r.Version, digest})
		if err != nil {
			t.Fatal(err)
		}
		public := g.ListTools()
		if digest == sha {
			if len(d.definitions) != 17 || d.validators["image.archive_for_video"] == nil {
				t.Fatal("missing fixed handoff")
			}
			if _, e := NewDesktopImage(g, &desktopconnection.CredentialConsumer{}, DesktopImagePolicy{r.Version, oldSHA}); e == nil {
				t.Fatal("old pin expanded")
			}
		}
		for _, tool := range public {
			if legacyImageImport(tool.Name) || tool.Name == "image.import" && digest == oldSHA {
				t.Fatal(tool.Name)
			}
		}
		for _, name := range []string{"image.import_prepare", "image.import_chunk", "image.import_commit", "image.import_status"} {
			if _, ok := d.definitions[name]; ok || siteBusinessTool(name) {
				t.Fatal(name)
			}
			if _, status, _ := g.CallVerified(t.Context(), name, map[string]any{}, p, pid); status != 404 {
				t.Fatal(name, status)
			}
		}
		args := map[string]any{"project_id": pid, "artifact_id": fixed, "purpose": "reference"}
		if _, _, _, err := UnwrapInvocation(r.Tools, map[string]any{"name": "image.import", "arguments": args}); (err == nil) != (digest == sha) {
			t.Fatal("dynamic binding", err)
		}
		for _, tool := range SiteTools(append([]ToolDefinition(nil), r.Tools...)) {
			if legacyImageImport(tool.Name) || tool.Name == "image.import" && digest == oldSHA {
				t.Fatal("site", tool.Name)
			}
		}
		found, err := Discover(r.Tools, map[string]any{"name": "image.import", "include_schema": true})
		if err != nil || strings.Contains(string(imageJSON(t, found)), "content_base64") {
			t.Fatal("discover binding", err)
		}
		if _, err := d.arguments("image.import", imageJSON(t, args)); (err == nil) != (digest == sha) {
			t.Fatal("binding", err)
		}
		for _, bad := range []map[string]any{{"content_base64": "eA=="}, {"project_id": pid, "artifact_id": "art-local", "purpose": "source"}, {"project_id": pid, "artifact_id": fixed, "purpose": "source", "bytes": "x"}} {
			if _, status, _ := g.CallVerified(t.Context(), "image.import", bad, p, pid); status != 400 {
				t.Fatal(status)
			}
			if _, err := d.arguments("image.import", imageJSON(t, bad)); err == nil {
				t.Fatal("legacy")
			}
		}
		for _, nested := range []any{map[string]any{"source_content_ref": map[string]any{}}, []any{map[string]any{"payload_base64": "eA=="}}, map[string]any{"mask": "local"}, map[string]any{"reference_images": []string{"art-old"}}, map[string]any{"file": "https://private.invalid"}, map[string]any{"data_url": "x"}} {
			bad := map[string]any{"prompt": "draw", "workflow_params": map[string]any{"item": nested}}
			if _, err := d.arguments("image.create", imageJSON(t, bad)); err == nil {
				t.Fatal("desktop")
			}
			if _, status, _ := g.CallVerified(t.Context(), "image.create", bad, p, pid); status != 400 {
				t.Fatal("gateway", status)
			}
			if _, status, _ := g.call(t.Context(), "image.budget", map[string]any{"tool": "image.create", "arguments": bad}, nil); status != 400 {
				t.Fatal("quote", status)
			}
			if _, _, _, err := UnwrapInvocation(public, map[string]any{"name": "image.create", "arguments": bad}); err == nil {
				t.Fatal("dynamic")
			}
		}
	}
}

func TestFixedImageCapabilityLimits(t *testing.T) {
	data := imageCapabilityFixture()
	for _, name := range []string{"midjourney", "image-sr", "apimart"} {
		data["engines"] = append(data["engines"].([]any), map[string]any{"engine": name, "enabled": true, "model": name})
	}
	data["import"] = map[string]any{"source": "station_artifact_id", "formats": []string{"image/png"}, "max_image_bytes": 20971520, "max_pixels": 40000000, "max_chunk_bytes": 1}
	out, e := projectDesktopImageCapabilities(imageCapabilityEnvelope(t, data, false), "0.7.0")
	raw, _ := json.Marshal(out)
	if e != nil || strings.Contains(string(raw), "chunk") || !strings.Contains(string(raw), "station_artifact_id") {
		t.Fatal(e)
	}
}

func TestImageResultVersionSelector(t *testing.T) {
	reg := fixedImageRegistration(t)
	g := NewGatewayWithClient(nil)
	g.services["image"] = reg
	_, digest, _ := imageDefinitions(reg)
	d, err := NewDesktopImage(g, &desktopconnection.CredentialConsumer{}, DesktopImagePolicy{reg.Version, digest})
	if err != nil {
		t.Fatal(err)
	}
	const name = "image.result"
	const task = "imgtask-0123456789abcdef"
	for _, original := range []bool{true, false} {
		args := map[string]any{"task_id": task, "original": original}
		if _, err := d.arguments(name, imageJSON(t, args)); err != nil {
			t.Fatal(err)
		}
		_, inner, _, err := UnwrapInvocation(g.ListTools(), map[string]any{"name": name, "arguments": args})
		if err != nil || inner["original"] != original || args["original"] != original {
			t.Fatal("lost version selector", err)
		}
		if validImageArguments("image.status", args) || validImageArguments("image.budget", map[string]any{"tool": name, "arguments": args}) {
			t.Fatal("selector outside image.result")
		}
	}
	for _, args := range []map[string]any{
		{"original": true}, {"task_id": task, "original": "true"}, {"task_id": task, "original": nil},
		{"task_id": task, "original": true, "execution_proof_only": true}, {"task_id": task, "original": false, "content_base64": "x"},
		{"task_id": task, "original": true, "options": map[string]any{"original": true}}, {"task_id": task, "original": true, "download_url": "x"},
	} {
		if validImageArguments(name, args) {
			t.Fatal("invalid selector", args)
		}
	}
}

func TestImagePollIdentity(t *testing.T) {
	pid, fixed := desktopArtifactID(), "vfa1_"+desktopArtifactID()
	for _, state := range []string{"wait", "status", "key", "wrongProject", "wrongKey", "wrongTask", "wrongNested", "wrongFixed"} {
		t.Run(state, func(t *testing.T) {
			name := "image.status"
			args := map[string]any{"task_id": "original"}
			data := map[string]any{"task_id": "original", "status": "completed"}
			switch state {
			case "key", "wrongProject", "wrongKey":
				args = map[string]any{"project_id": pid, "idempotency_key": "recover"}
				data["project_id"] = pid
				if state == "wrongProject" {
					data["project_id"] = desktopArtifactID()
				}
				if state == "wrongKey" {
					data["idempotency_key"] = "other"
				}
			case "wrongTask":
				data["task_id"] = "other"
			case "wait", "wrongNested", "wrongFixed":
				name = "image.wait"
				result := map[string]any{"task_id": "original", "project_id": pid, "artifact_id": fixed}
				data["result"], data["artifact_id"] = result, fixed
				if state == "wrongNested" {
					result["task_id"] = "other"
				}
				if state == "wrongFixed" {
					result["artifact_id"] = "vfa1_" + desktopArtifactID()
				}
			}
			raw, _ := json.Marshal(map[string]any{"structuredContent": data})
			out, ok := imageReadResult(name, args, pid, raw)
			if ok == strings.HasPrefix(state, "wrong") || !ok && len(out) != 0 {
				t.Fatal("unexpected poll receipt", string(out))
			}
		})
	}
}

func TestImageReceiptProjection(t *testing.T) {
	pid, task := desktopArtifactID(), "imgtask-0123456789abcdef"
	fixed, sha := "vfa1_"+desktopArtifactID(), strings.Repeat("a", 64)
	for _, state := range []string{"valid", "original", "wrongKind", "missingKind", "originalOnly", "wrongProject", "wrongTask", "wrongLead", "badSHA", "legacy", "missing", "badIndex", "wrongCount", "unknownMime"} {
		t.Run(state, func(t *testing.T) {
			args := map[string]any{"task_id": task, "original": state == "original"}
			slot := map[string]any{"index": 0, "artifact_id": fixed, "sha256": sha, "size_bytes": 5, "media_type": "image/png", "content_base64": "private"}
			data := map[string]any{"task_id": task, "project_id": pid, "engine": "moss-image", "status": "completed", "received_count": 1, "outputs": []any{slot}, "url": "private"}
			for k, v := range slot {
				data[k] = v
			}
			switch state {
			case "original", "wrongKind":
				data["result_kind"] = "original"
			case "missingKind":
				args["original"] = true
			case "originalOnly":
				slot["delivery"] = "original_only"
			case "wrongProject":
				data["project_id"] = desktopArtifactID()
			case "wrongTask":
				data["task_id"] = "other"
			case "wrongLead":
				slot["artifact_id"] = "vfa1_" + desktopArtifactID()
			case "badSHA":
				slot["sha256"] = "bad"
			case "legacy":
				slot["artifact_id"] = "art-0123456789abcdef"
			case "missing":
				delete(data, "outputs")
			case "badIndex":
				slot["index"] = -1
			case "wrongCount":
				data["received_count"] = 2
			case "unknownMime":
				slot["media_type"] = "image/svg+xml"
			}
			raw, _ := json.Marshal(map[string]any{"content": []any{map[string]string{"type": "text", "text": "private"}}, "structuredContent": data})
			result, ok := imageReadResult("image.result", args, pid, raw)
			if state != "valid" && state != "original" {
				if ok {
					t.Fatal("invalid success", state)
				}
				return
			}
			if !ok || strings.Contains(string(result), "private") || strings.Count(string(result), fixed) != 4 {
				t.Fatal(string(result))
			}
			var both struct {
				Data    json.RawMessage         `json:"structuredContent"`
				Content []struct{ Text string } `json:"content"`
			}
			if json.Unmarshal(result, &both) != nil || len(both.Content) != 1 || both.Content[0].Text != string(both.Data) {
				t.Fatal("inconsistent representations")
			}
		})
	}
}

func TestImageBindingSchema(t *testing.T) {
	for _, field := range []string{"pattern", "required", "enum", "additionalProperties"} {
		r := fixedImageRegistration(t)
		for _, tool := range r.Tools {
			if tool.Name != "image.import" {
				continue
			}
			if !fixedImageDefinition(tool) {
				t.Fatal("current binding hidden")
			}
			props := tool.InputSchema["properties"].(map[string]any)
			switch field {
			case "pattern":
				delete(props["artifact_id"].(map[string]any), field)
			case "enum":
				props["purpose"].(map[string]any)[field] = []any{"source", "mask", "style", "upload"}
			default:
				delete(tool.InputSchema, field)
			}
			if fixedImageDefinition(tool) {
				t.Fatal(field)
			}
		}
		if _, _, err := imageDefinitions(r); err == nil {
			t.Fatal("incomplete fixed catalog", field)
		}
		for _, tool := range SiteTools(r.Tools) {
			if tool.Name == "image.import" {
				t.Fatal("published", field)
			}
		}
		args := map[string]any{"project_id": desktopArtifactID(), "artifact_id": "vfa1_" + desktopArtifactID(), "purpose": "reference"}
		if _, _, _, err := UnwrapInvocation(r.Tools, map[string]any{"name": "image.import", "arguments": args}); err == nil {
			t.Fatal("invoked", field)
		}
	}
}

func TestImageBindingFailure(t *testing.T) {
	id, pid := "vfa1_"+desktopArtifactID(), desktopArtifactID()
	args := map[string]any{"project_id": pid, "artifact_id": id, "purpose": "style"}
	data := map[string]any{"status": "completed", "project_id": pid, "artifact_id": id, "purpose": "style"}
	check := func(failed bool, project string, want bool) {
		t.Helper()
		raw := imageJSON(t, map[string]any{"isError": failed, "structuredContent": data})
		result, ok := imageReadResult("image.import", args, project, raw)
		if ok != want || failed && (strings.Contains(string(result), id) || !strings.Contains(string(result), "project_access_denied") || !strings.Contains(string(result), `"retryable":false`)) {
			t.Fatal("binding", string(result))
		}
	}
	check(false, pid, true)
	check(false, desktopArtifactID(), false)
	data["project_id"] = desktopArtifactID()
	check(false, pid, false)
	data["project_id"] = pid
	data["error"] = map[string]any{"code": "project_access_denied", "retryable": false, "artifact_id": id}
	check(false, pid, false)
	check(true, pid, true)
}

func TestImageCapabilityImportLimits(t *testing.T) {
	data := imageCapabilityFixture()
	limits := data["import"].(map[string]any)
	for _, source := range []string{"", "station_artifact_id", "legacy_upload"} {
		if source != "" {
			limits["source"] = source
		}
		raw := imageCapabilityEnvelope(t, data, false)
		reply, ok := businessMediaReply(raw, "image.capabilities", nil)
		if ok != (source != "legacy_upload") {
			t.Fatal(source)
		}
		if !ok {
			continue
		}
		b, _ := json.Marshal(reply)
		for _, private := range []string{"max_chunk_bytes", "max_single_call_bytes", "delete_tool", "source_url"} {
			if strings.Contains(string(b), private) {
				t.Fatal(private)
			}
		}
		if strings.Contains(string(b), "station_artifact_id") != (source != "") {
			t.Fatal("source mismatch")
		}
	}
}

func TestImageBindingReceipt(t *testing.T) {
	id := "vfa1_" + desktopArtifactID()
	args := map[string]any{"project_id": desktopArtifactID(), "artifact_id": id, "purpose": "reference"}
	data := map[string]any{"status": "completed", "artifact_id": id, "purpose": "reference", "filename": "private"}
	for _, wrong := range []bool{false, true} {
		if wrong {
			data["artifact_id"] = "vfa1_" + desktopArtifactID()
		}
		raw, _ := json.Marshal(map[string]any{"structuredContent": data})
		result, ok := imageReadResult("image.import", args, "", raw)
		if ok == wrong || strings.Contains(string(result), "private") {
			t.Fatal("bad binding")
		}
	}
}

func TestImageCapabilitySnapshotFromService(t *testing.T) {
	path := os.Getenv("STUDIO_TEST_IMAGE_CAPABILITIES")
	if path == "" {
		t.Skip("requires an offline Image capability snapshot")
	}
	raw, err := os.ReadFile(path)
	var data map[string]any
	if err != nil || json.Unmarshal(raw, &data) != nil {
		t.Fatal("invalid snapshot")
	}
	if _, err := projectDesktopImageCapabilities(imageCapabilityEnvelope(t, data, false), data["service_version"].(string)); err != nil {
		t.Fatal(err)
	}
}
