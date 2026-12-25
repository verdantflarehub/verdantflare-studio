package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/testdb"
	"github.com/verdantflarehub/verdantflare-studio/migrations"
)

func desktopImageRegistration(t *testing.T) ServiceRegistration {
	t.Helper()
	raw, e := os.ReadFile("testdata/image-tools.json")
	if e != nil {
		t.Fatal(e)
	}
	var snapshot struct {
		Tools []ToolDefinition `json:"tools"`
	}
	if json.Unmarshal(raw, &snapshot) != nil {
		t.Fatal("invalid actual-schema snapshot")
	}
	return ServiceRegistration{Domain: "image", Version: "0.7.0", Endpoint: "https://image.example.invalid/mcp", Tools: snapshot.Tools}
}
func desktopImageSchema(t *testing.T) *DesktopImage {
	t.Helper()
	r := desktopImageRegistration(t)
	_, sha, e := imageDefinitions(r)
	if e != nil {
		t.Fatal(e)
	}
	g := &Gateway{httpClient: &http.Client{}, services: map[string]ServiceRegistration{"image": r}}
	d, e := NewDesktopImage(g, &desktopconnection.CredentialConsumer{}, DesktopImagePolicy{r.Version, sha})
	if e != nil {
		t.Fatal(e)
	}
	return d
}
func imageJSON(t *testing.T, value any) []byte {
	t.Helper()
	b, e := json.Marshal(value)
	if e != nil {
		t.Fatal(e)
	}
	return b
}

func TestDesktopImageBoundaryActualSchemas(t *testing.T) {
	d := desktopImageSchema(t)
	valid := map[string]string{
		"image.capabilities": `{}`, "image.create": `{"prompt":"render","workflow_params":{"seed":1,"enabled":true},"layout":{"items":[]}}`,
		"image.edit": `{"source_artifact_id":"native-image","prompt":"edit"}`, "image.inpaint": `{"source_artifact_id":"native-image","mask_artifact_id":"mask","prompt":"fix"}`,
		"image.faceswap": `{"target_artifact_id":"target","source_identity_artifact_id":"identity","restore_face":false}`,
		"image.status":   `{"task_id":"native-task"}`, "image.result": `{"task_id":"native-task","execution_proof_only":true}`,
		"image.cancel": `{"task_id":"native-task"}`, "image.list": `{"limit":50,"offset":0}`,
		"image.rate_content":   `{"version_id":"native-image","rating":"nsfw","reason":"classified"}`,
		"image.import":         `{"project_id":"project","filename":"x.png","expected_sha256":"` + strings.Repeat("a", 64) + `","content_base64":"eA=="}`,
		"image.import_prepare": `{"project_id":"project","idempotency_key":"key","filename":"x.png","size":1,"sha256":"` + strings.Repeat("a", 64) + `","purpose":"reference","source_content_ref":null}`,
		"image.import_chunk":   `{"project_id":"project","import_id":"import","offset":0,"content_base64":"eA==","sha256":"` + strings.Repeat("a", 64) + `"}`,
		"image.import_status":  `{"project_id":"project","import_id":"import"}`, "image.import_commit": `{"project_id":"project","import_id":"import"}`, "image.import_delete": `{"project_id":"project","import_id":"import"}`,
	}
	if len(valid) != len(desktopImageNames) {
		t.Fatal("coverage must include exact directory")
	}
	for name, raw := range valid {
		t.Run(name, func(t *testing.T) {
			if _, e := d.arguments(name, []byte(raw)); e != nil {
				t.Fatal(e)
			}
		})
	}
	for _, raw := range []string{`null`, `[]`, `{"prompt":"x","prompt":"y"}`, `{"prompt":"x"} {}`, `{}`, `{"prompt":1}`, `{"prompt":"x","engine":"hidden"}`, `{"prompt":"x","unknown":true}`, `{"prompt":"x","channel_authority":{}}`, `{"prompt":"x","comfyui_authority":{}}`, `{"prompt":"x","channel_runtime":{}}`, `{"prompt":"x","comfyui_workflow":{}}`, `{"prompt":"x","steps":1.5}`, `{"prompt":"x","seed":NaN}`, strings.Repeat(" ", 5<<20) + `{}`} {
		if _, e := d.arguments("image.create", []byte(raw)); e == nil {
			t.Fatal("invalid arguments accepted")
		}
	}
	for _, name := range []string{"artifact.import", "image.generate", "image.hidden", "Image.create"} {
		if _, e := d.arguments(name, []byte(`{}`)); !errors.Is(e, project.ErrForbidden) {
			t.Fatal(name, e)
		}
	}
}
func TestDesktopImageBoundaryReleasePinAndNoExternalSchema(t *testing.T) {
	r := desktopImageRegistration(t)
	_, sha, _ := imageDefinitions(r)
	g := &Gateway{httpClient: &http.Client{}, services: map[string]ServiceRegistration{"image": r}}
	for _, policy := range []DesktopImagePolicy{{"0.6.0", sha}, {r.Version, strings.Repeat("a", 64)}} {
		if _, e := NewDesktopImage(g, &desktopconnection.CredentialConsumer{}, policy); e == nil {
			t.Fatal("unapproved release accepted")
		}
	}
	if _, e := NewDesktopImage(nil, nil, DesktopImagePolicy{}); e == nil {
		t.Fatal("missing dependencies accepted")
	}
	r.Tools[0].InputSchema["$ref"] = "https://must-not-load.example.invalid/schema"
	_, sha, _ = imageDefinitions(r)
	g.services["image"] = r
	if _, e := NewDesktopImage(g, &desktopconnection.CredentialConsumer{}, DesktopImagePolicy{r.Version, sha}); e == nil {
		t.Fatal("external reference accepted")
	}
	r = desktopImageRegistration(t)
	r.Tools = append(r.Tools, r.Tools[0])
	if _, _, e := imageDefinitions(r); e == nil {
		t.Fatal("duplicate directory accepted")
	}
	r = desktopImageRegistration(t)
	r.Tools = r.Tools[1:]
	if _, _, e := imageDefinitions(r); e == nil {
		t.Fatal("incomplete directory accepted")
	}
}
func TestDesktopImageBoundaryNativeMCPResults(t *testing.T) {
	for _, raw := range []string{`{"content":[]}`, `{"content":[{"type":"text","text":"denied"}],"isError":true}`, `{"content":[{"type":"text","text":"ok"}],"structuredContent":{"task_id":"native-task","seed":9007199254740991}}`} {
		if _, e := decodeDesktopImageResult([]byte(raw)); e != nil {
			t.Fatal(raw, e)
		}
	}
	for _, raw := range []string{`null`, `[]`, `{}`, `{"content":null}`, `{"content":{}}`, `{"content":[null]}`, `{"content":[{"type":"text","text":null}]}`, `{"content":[{"type":"image","data":"eA=="}]}`, `{"content":[],"structuredContent":null}`, `{"content":[],"isError":"false"}`, `{"content":[],"isError":false,"isError":true}`, `{"content":[]} {}`} {
		if _, e := decodeDesktopImageResult([]byte(raw)); e == nil {
			t.Fatal("malformed MCP result accepted", raw)
		}
	}
}

func imageCapabilityFixture() map[string]any {
	engines := []any{}
	for _, name := range []string{"codex", "gemini", "grok", "google-flow", "moss-image", "comfyui"} {
		engine := map[string]any{"engine": name, "model": "model-" + name, "enabled": true, "accounts": []string{"PRIVATE"}, "endpoint": "PRIVATE", "configured": true}
		if name == "comfyui" {
			engine["model_catalog"] = []any{map[string]any{"model_id": "comfyui:flow@1.0.0", "available": true, "operations": []string{"edit"}, "worker_image_digest": "PRIVATE", "exposed_inputs": []any{
				map[string]any{"name": "steps", "param_type": "integer", "value_type": "integer", "required": true, "minimum": 1, "maximum": 50, "default": 20, "enum": []any{1, 20, 50}},
				map[string]any{"name": "mode", "param_type": "enum", "required": false, "enum_values": []string{"fast", "quality"}, "default": "fast"},
				map[string]any{"name": "flag", "param_type": "boolean", "required": false, "enum": []bool{false, true}, "default": false},
				map[string]any{"name": "prompt", "param_type": "string", "required": true, "min_length": 1, "max_length": 4000},
			}}}
		}
		if name == "moss-image" {
			engine["limits"] = map[string]any{"max_dimension": 2048, "max_layout_items": 32, "max_reference_images": 3, "resolutions": []string{"1k", "2k"}, "endpoint": "PRIVATE"}
			engine["scene_edit"] = map[string]any{"configured": false, "mode": "edit", "max_style_references": 1, "runtime_readiness": "not_checked", "endpoint": "PRIVATE"}
		}
		engines = append(engines, engine)
	}
	return map[string]any{"service_version": "0.7.0", "default_engine": "codex", "engines": engines, "import": map[string]any{"delete_tool": "image.import_delete", "source_url": false, "max_image_bytes": 20971520, "max_single_call_bytes": 3145728, "max_chunk_bytes": 524288, "max_pixels": 40000000, "stale_import_seconds": 3600, "formats": []string{"PNG", "JPEG", "WEBP"}, "endpoint": "PRIVATE"}, "content_rating": map[string]any{"tool": "image.rate_content", "rubric_version": "rubric v1.0", "supported": true, "add_only": true, "admin": "PRIVATE"}}
}
func imageCapabilityEnvelope(t *testing.T, data map[string]any, textOnly bool) []byte {
	out := map[string]any{"content": []any{map[string]any{"type": "text", "text": string(imageJSON(t, data))}}, "_meta": map[string]any{"token": "PRIVATE"}}
	if !textOnly {
		out["structuredContent"] = data
		out["content"] = []any{map[string]any{"type": "text", "text": "PRIVATE"}}
	}
	return imageJSON(t, out)
}
func TestDesktopImageBoundaryCapabilityProjection(t *testing.T) {
	for _, textOnly := range []bool{false, true} {
		result, e := projectDesktopImageCapabilities(imageCapabilityEnvelope(t, imageCapabilityFixture(), textOnly), "0.7.0")
		if e != nil {
			t.Fatal(e)
		}
		raw := imageJSON(t, result)
		if strings.Contains(string(raw), "PRIVATE") || strings.Contains(string(raw), "configured") || strings.Contains(string(raw), "worker_image") {
			t.Fatal("administrative data escaped")
		}
		envelope, e := decodeDesktopImageResult(raw)
		if e != nil {
			t.Fatal(e)
		}
		data := envelope["structuredContent"].(map[string]any)
		text := envelope["content"].([]any)[0].(map[string]any)["text"].(string)
		if string(imageJSON(t, data)) != text {
			t.Fatal("text and structured projection differ")
		}
		engines := data["engines"].([]any)
		moss := engines[4].(map[string]any)
		scene := moss["scene_edit"].(map[string]any)
		if scene["available"] != false || scene["max_style_references"] != json.Number("1") || moss["limits"].(map[string]any)["max_dimension"] != json.Number("2048") {
			t.Fatal("business limits or availability lost")
		}
		inputs := engines[5].(map[string]any)["model_catalog"].([]any)[0].(map[string]any)["exposed_inputs"].([]any)
		if inputs[0].(map[string]any)["maximum"] != json.Number("50") || inputs[1].(map[string]any)["enum_values"].([]any)[1] != "quality" || inputs[2].(map[string]any)["enum"].([]any)[0] != false || inputs[3].(map[string]any)["max_length"] != json.Number("4000") {
			t.Fatal("input constraints lost")
		}
	}
}
func TestDesktopImageBoundaryCapabilityFailures(t *testing.T) {
	mutations := []func(map[string]any){
		func(d map[string]any) { d["service_version"] = "0.8.0" }, func(d map[string]any) { d["default_engine"] = "hidden" },
		func(d map[string]any) { d["engines"].([]any)[0].(map[string]any)["engine"] = "hidden" }, func(d map[string]any) { d["engines"].([]any)[0].(map[string]any)["enabled"] = 1 },
		func(d map[string]any) { d["engines"] = d["engines"].([]any)[:5] }, func(d map[string]any) { delete(d["import"].(map[string]any), "max_chunk_bytes") },
		func(d map[string]any) {
			d["engines"].([]any)[4].(map[string]any)["scene_edit"].(map[string]any)["configured"] = "true"
		},
		func(d map[string]any) {
			d["engines"].([]any)[5].(map[string]any)["model_catalog"].([]any)[0].(map[string]any)["exposed_inputs"].([]any)[0].(map[string]any)["default"] = map[string]string{"token": "PRIVATE"}
		},
		func(d map[string]any) {
			d["engines"].([]any)[5].(map[string]any)["model_catalog"].([]any)[0].(map[string]any)["exposed_inputs"].([]any)[0].(map[string]any)["enum"] = []any{map[string]string{"token": "PRIVATE"}}
		},
	}
	for _, mutate := range mutations {
		d := imageCapabilityFixture()
		mutate(d)
		if _, e := projectDesktopImageCapabilities(imageCapabilityEnvelope(t, d, false), "0.7.0"); e == nil {
			t.Fatal("invalid capability accepted")
		}
	}
	for _, textOnly := range []bool{false, true} {
		data := map[string]any{"error": map[string]any{"code": "PROJECT_DENIED", "retryable": false, "message": "PRIVATE", "token": "PRIVATE"}}
		raw := imageCapabilityEnvelope(t, data, textOnly)
		var env map[string]any
		json.Unmarshal(raw, &env)
		env["isError"] = true
		out, e := projectDesktopImageCapabilities(imageJSON(t, env), "0.7.0")
		if e != nil {
			t.Fatal(e)
		}
		b := imageJSON(t, out)
		if strings.Contains(string(b), "PRIVATE") || !strings.Contains(string(b), `"isError":true`) {
			t.Fatal("error changed or leaked")
		}
	}
}

type desktopImageCore struct {
	mu     sync.Mutex
	reply  map[string]any
	denied bool
}

func (*desktopImageCore) Receiver() string { return "core" }
func (c *desktopImageCore) Call(context.Context, string, any) ([]byte, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.denied {
		return nil, errors.New("fixture revoked")
	}
	return json.Marshal(c.reply)
}

type desktopImageFixture struct {
	consumer   *desktopconnection.CredentialConsumer
	store      *desktopconnection.Store
	core       *desktopImageCore
	connection desktopconnection.Connection
	requestID  string
	identity   desktopconnection.BrowserIdentity
}

func newDesktopImageFixture(t *testing.T) *desktopImageFixture {
	return newDesktopImageFixtureScope(t, desktopconnection.WorkBuddyImageScope)
}

func newDesktopImageFixtureScope(t *testing.T, scope string) *desktopImageFixture {
	t.Helper()
	ctx := t.Context()
	db := testdb.New(t)
	if e := migrations.Apply(ctx, db); e != nil {
		t.Fatal(e)
	}
	p := desktopconnection.BrowserIdentity{StationID: desktopArtifactID(), OrganizationID: desktopArtifactID(), SubjectID: desktopArtifactID(), Kind: "business_browser"}
	store, e := desktopconnection.New(db, p.StationID, "https://studio.example.invalid", "dev", desktopArtifactBrowser{p}, desktopArtifactIntent{})
	if e != nil {
		t.Fatal(e)
	}
	c, e := store.Create(ctx, "browser-fixture", desktopArtifactID(), desktopconnection.CreateRequest{IntentID: desktopArtifactID(), DeviceID: "device-fixture", HostProductID: "workbuddy", ScopeID: scope, EnvironmentRef: "dev", ReleaseID: "release-1", ManifestSHA256: strings.Repeat("a", 64), Label: "Desktop"})
	if e != nil {
		t.Fatal(e)
	}
	core := &desktopImageCore{reply: map[string]any{"credential_id": desktopArtifactID(), "kind": "business_mcp", "station_id": c.StationID, "organization_id": c.OrganizationID, "subject_id": c.OwnerUserID, "connection_id": c.ConnectionID, "device_id": c.DeviceID, "host_product_id": c.HostProductID, "resource": "https://studio.example.invalid/mcp/desktop/" + c.ConnectionID, "scope_id": c.ScopeID, "connection_revision": c.Revision, "authorization_epoch": c.AuthorizationEpoch, "mapping_id": desktopArtifactID(), "mapping_epoch": 1, "expires_at": time.Now().Add(time.Hour).UTC()}}
	consumer, e := desktopconnection.NewCredentialConsumer(store, core)
	if e != nil {
		t.Fatal(e)
	}
	return &desktopImageFixture{consumer, store, core, c, desktopArtifactID(), p}
}
func (f *desktopImageFixture) resolve(ctx context.Context) (*desktopconnection.CredentialAuthorization, error) {
	return f.consumer.Resolve(ctx, "synthetic-external-token", f.connection.ConnectionID, f.requestID)
}
func (f *desktopImageFixture) change(key string, value any) {
	f.core.mu.Lock()
	f.core.reply[key] = value
	f.core.mu.Unlock()
}
func desktopImagePeer(t *testing.T, f *desktopImageFixture, handler http.HandlerFunc) (*DesktopImage, *Gateway) {
	t.Helper()
	peer := httptest.NewTLSServer(handler)
	t.Cleanup(peer.Close)
	r := desktopImageRegistration(t)
	r.Endpoint = peer.URL + "/mcp"
	_, sha, e := imageDefinitions(r)
	if e != nil {
		t.Fatal(e)
	}
	g := &Gateway{httpClient: peer.Client(), services: map[string]ServiceRegistration{"image": r}}
	d, e := NewDesktopImage(g, f.consumer, DesktopImagePolicy{r.Version, sha})
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("STUDIO_IMAGE_TOKEN", strings.Repeat("s", 32))
	return d, g
}
func imageReply(w http.ResponseWriter, r *http.Request, result any) {
	var rpc map[string]any
	json.NewDecoder(r.Body).Decode(&rpc)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": rpc["id"], "result": result})
}

// The following tests require the disposable PostgreSQL database and TLS peer;
// run on 5090 dev only, never as a local listener/service test.
func TestDesktopImageMidjourneyFailureReceipt(t *testing.T) {
	for _, reason := range []string{"local_validation_rejected", "provider_submit_rejected", "prompt_moderation_rejected", "submit_rejected"} {
		t.Run(reason, func(t *testing.T) {
			f := newDesktopImageFixture(t)
			native := json.RawMessage(`{"content":[],"structuredContent":{"task_id":"native-task","status":"failed","error":"` + reason + `"}}`)
			d, _ := desktopImagePeer(t, f, func(w http.ResponseWriter, r *http.Request) { imageReply(w, r, native) })
			for _, name := range []string{"image.status", "image.result"} {
				result, status, err := d.Call(t.Context(), f.resolve, name, []byte(`{"task_id":"native-task"}`))
				if err != nil || status != 200 || string(result.(json.RawMessage)) != string(native) {
					t.Fatalf("%s: status=%d err=%v receipt changed", name, status, err)
				}
			}
		})
	}
}

func TestDesktopImageTLSIdentityDirectoryAndNativeError(t *testing.T) {
	f := newDesktopImageFixture(t)
	calls := 0
	native := json.RawMessage(`{"content":[{"type":"text","text":"project denied"}],"structuredContent":{"error":{"code":"project_access_denied"},"seed":9007199254740991},"isError":true}`)
	d, g := desktopImagePeer(t, f, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("s", 32) || r.Header.Get("X-User-Id") != f.identity.SubjectID || r.Header.Get("X-Organization-Id") != f.identity.OrganizationID || r.Header.Get("X-Request-Id") != f.requestID || r.Header.Get("X-Project-Id") != "" || r.Header.Get("Cookie") != "" || r.Header.Get("X-VF-Include-NSFW") != "" {
			t.Error("untrusted identity, external credential or default project forwarded")
		}
		raw, _ := io.ReadAll(r.Body)
		if strings.Contains(string(raw), "prj_studio_default") || strings.Contains(string(raw), "synthetic-external-token") {
			t.Error("default context leaked")
		}
		r.Body = io.NopCloser(strings.NewReader(string(raw)))
		imageReply(w, r, native)
	})
	tools, e := d.Tools(t.Context(), f.resolve)
	if e != nil || len(tools) != 16 {
		t.Fatal(e, len(tools))
	}
	tools[0].InputSchema["type"] = "broken"
	if e := d.current(); e != nil {
		t.Fatal("directory caller mutated registry")
	}
	result, status, e := d.Call(t.Context(), f.resolve, "image.status", []byte(`{"task_id":"native-task"}`))
	if e != nil || status != 200 || calls != 1 {
		t.Fatal(e, status, calls)
	}
	if string(result.(json.RawMessage)) != string(native) {
		t.Fatal("native result changed")
	}
	if _, _, e = d.Call(t.Context(), f.resolve, "image.generate", []byte(`{}`)); e == nil || calls != 1 {
		t.Fatal("hidden alias dispatched")
	}
	g.mu.Lock()
	reg := g.services["image"]
	reg.Version = "0.8.0"
	g.services["image"] = reg
	g.mu.Unlock()
	if _, _, e = d.Call(t.Context(), f.resolve, "image.status", []byte(`{"task_id":"native-task"}`)); e == nil || calls != 1 {
		t.Fatal("changed release dispatched")
	}
	if _, e = d.Tools(t.Context(), f.resolve); e == nil {
		t.Fatal("changed release listed")
	}
}
func TestDesktopImageTLSLongCallFreshIdentity(t *testing.T) {
	f := newDesktopImageFixture(t)
	calls := 0
	d, _ := desktopImagePeer(t, f, func(w http.ResponseWriter, r *http.Request) {
		calls++
		time.Sleep(2100 * time.Millisecond)
		imageReply(w, r, map[string]any{"content": []any{map[string]string{"type": "text", "text": "completed"}}, "structuredContent": map[string]string{"task_id": "same-task"}})
	})
	_, status, e := d.Call(t.Context(), f.resolve, "image.faceswap", []byte(`{"target_artifact_id":"target","source_identity_artifact_id":"identity"}`))
	if e != nil || status != 200 || calls != 1 {
		t.Fatal("fresh same-request authorization failed", e, status, calls)
	}
}
func TestDesktopImageTLSPostCallAuthorityChange(t *testing.T) {
	for _, mode := range []string{"mapping", "epoch", "request", "revoked", "deleted", "schema"} {
		t.Run(mode, func(t *testing.T) {
			f := newDesktopImageFixture(t)
			calls := 0
			var g *Gateway
			d, gw := desktopImagePeer(t, f, func(w http.ResponseWriter, r *http.Request) {
				calls++
				switch mode {
				case "mapping":
					f.change("mapping_id", desktopArtifactID())
				case "epoch":
					f.change("mapping_epoch", 2)
				case "request":
					f.requestID = desktopArtifactID()
				case "revoked":
					f.core.mu.Lock()
					f.core.denied = true
					f.core.mu.Unlock()
				case "deleted":
					if _, e := f.store.Delete(t.Context(), "browser-fixture", desktopArtifactID(), f.connection.ConnectionID, f.connection.Revision); e != nil {
						t.Error(e)
					}
				case "schema":
					g.mu.Lock()
					reg := g.services["image"]
					reg.Tools[0].Description += " changed"
					g.services["image"] = reg
					g.mu.Unlock()
				}
				imageReply(w, r, map[string]any{"content": []any{}, "structuredContent": map[string]string{"task_id": "accepted-remote-work"}})
			})
			g = gw
			result, _, e := d.Call(t.Context(), f.resolve, "image.status", []byte(`{"task_id":"same-task"}`))
			if e == nil || result != nil || calls != 1 {
				t.Fatal("authority change released result or retried", mode, e, calls)
			}
		})
	}
}
func TestDesktopImageTLSPreDispatchIdentityAndSchema(t *testing.T) {
	f := newDesktopImageFixture(t)
	calls := 0
	d, g := desktopImagePeer(t, f, func(w http.ResponseWriter, r *http.Request) {
		calls++
		imageReply(w, r, map[string]any{"content": []any{}})
	})
	forged := func(context.Context) (*desktopconnection.CredentialAuthorization, error) {
		return &desktopconnection.CredentialAuthorization{}, nil
	}
	foreign := newDesktopImageFixture(t)
	for _, resolve := range []DesktopArtifactIdentity{nil, forged, foreign.resolve} {
		if _, _, e := d.Call(t.Context(), resolve, "image.status", []byte(`{"task_id":"same-task"}`)); e == nil || calls != 0 {
			t.Fatal("forged authorization dispatched")
		}
	}
	for _, token := range []string{"short", strings.Repeat("s", 32) + " bad"} {
		t.Setenv("STUDIO_IMAGE_TOKEN", token)
		if _, _, e := d.Call(t.Context(), f.resolve, "image.status", []byte(`{"task_id":"same-task"}`)); e == nil || calls != 0 {
			t.Fatal("bad service credential dispatched")
		}
	}
	t.Setenv("STUDIO_IMAGE_TOKEN", strings.Repeat("s", 32))
	g.mu.Lock()
	reg := g.services["image"]
	reg.Tools[0].InputSchema["required"] = []string{"new_required"}
	g.services["image"] = reg
	g.mu.Unlock()
	if _, _, e := d.Call(t.Context(), f.resolve, "image.status", []byte(`{"task_id":"same-task"}`)); e == nil || calls != 0 {
		t.Fatal("same-version schema change dispatched")
	}
	// Exercise the last dispatch check independently of DesktopImage.current.
	tool := d.definitions["image.create"]
	if _, _, e := g.callPinned(t.Context(), tool.Name, map[string]any{"prompt": "x"}, map[string]string{"X-Request-Id": f.requestID}, d.policy.Version, imageDefinitionSHA(tool)); e == nil || calls != 0 {
		t.Fatal("dispatch window schema guard missing")
	}
}
func TestDesktopImageTLSMalformedRedirectAndCancellation(t *testing.T) {
	for _, mode := range []string{"redirect", "duplicate", "null-result", "wrong-id", "wrong-type", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			f := newDesktopImageFixture(t)
			calls := 0
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			d, _ := desktopImagePeer(t, f, func(w http.ResponseWriter, r *http.Request) {
				calls++
				switch mode {
				case "redirect":
					w.Header().Set("Location", "/credential-sink")
					w.WriteHeader(302)
				case "duplicate":
					io.WriteString(w, `{"jsonrpc":"2.0","result":{"content":[]},"result":null}`)
				case "null-result":
					imageReply(w, r, nil)
				case "wrong-id":
					json.NewEncoder(w).Encode(map[string]any{"jsonrpc": "2.0", "id": "wrong-request", "result": map[string]any{"content": []any{}}})
				case "wrong-type":
					imageReply(w, r, map[string]any{"content": []any{}, "isError": "false"})
				case "cancel":
					// Consume the body so net/http can observe the client disconnect
					// while the handler waits instead of leaving unread TLS input.
					_, _ = io.Copy(io.Discard, r.Body)
					cancel()
					select {
					case <-r.Context().Done():
					case <-time.After(2 * time.Second):
						t.Error("downstream request did not observe cancellation")
					}
				}
			})
			result, _, e := d.Call(ctx, f.resolve, "image.status", []byte(`{"task_id":"same-task"}`))
			if e == nil || result != nil || calls != 1 {
				t.Fatal("invalid reply, redirect or cancellation accepted", e, calls)
			}
		})
	}
}

func TestDesktopImageBoundaryActualCapabilityAssembly(t *testing.T) {
	raw, e := os.ReadFile("testdata/image-capabilities.json")
	if e != nil {
		t.Fatal(e)
	}
	var snapshot struct {
		Data map[string]any `json:"data"`
	}
	if json.Unmarshal(raw, &snapshot) != nil {
		t.Fatal("invalid actual capability fixture")
	}
	projected, e := projectDesktopImageCapabilities(imageCapabilityEnvelope(t, snapshot.Data, false), "0.7.0")
	if e != nil {
		t.Fatal("actual Image capability is incompatible", e)
	}
	out := projected.(map[string]any)["structuredContent"].(map[string]any)
	if string(imageJSON(t, out["import"])) != string(imageJSON(t, snapshot.Data["import"])) || string(imageJSON(t, out["content_rating"])) != string(imageJSON(t, snapshot.Data["content_rating"])) {
		t.Fatal("actual business import/rating policy lost")
	}
	originals := snapshot.Data["engines"].([]any)
	engines := out["engines"].([]any)
	for i, source := range originals {
		original := source.(map[string]any)
		actual := engines[i].(map[string]any)
		if original["engine"] == "moss-image" && string(imageJSON(t, original["limits"])) != string(imageJSON(t, actual["limits"])) {
			t.Fatal("actual MOSS parameter limits lost")
		}
		if original["engine"] == "comfyui" {
			originalSlots := original["model_catalog"].([]any)[0].(map[string]any)["exposed_inputs"]
			actualSlots := actual["model_catalog"].([]any)[0].(map[string]any)["exposed_inputs"]
			if string(imageJSON(t, originalSlots)) != string(imageJSON(t, actualSlots)) {
				t.Fatal("actual ComfyUI exposed input contract lost")
			}
		}
	}
}
