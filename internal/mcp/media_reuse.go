package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"unicode/utf8"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

type mediaReceipt struct {
	Status      string `json:"status"`
	ArtifactID  string `json:"artifact_id,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
	Size        int64  `json:"size,omitempty"`
	MIME        string `json:"mime,omitempty"`
	UploadID    string `json:"upload_id,omitempty"`
	ContentPath string `json:"content_path,omitempty"`
}

func validMediaID(id string) bool {
	version, ok := strings.CutPrefix(id, "vfa1_")
	return ok && project.ValidID(version)
}
func mediaFromVersion(v project.ContentVersion) mediaReceipt {
	return mediaReceipt{Status: "hit", ArtifactID: "vfa1_" + v.VersionID, SHA256: v.SHA256, Size: v.Size, MIME: v.MIME}
}
func isMediaArtifactCall(name string, args map[string]any) bool {
	_, hasID := args["artifact_id"]
	return name == "artifact.lookup" || name == "artifact.read" && hasID ||
		name == "artifact.write" && (args["mode"] == "prepare_media" || args["mode"] == "commit_media")
}

// Only server-to-server calls receive the internal triple. Reading the
// content still requires the original project revision permission.
func (g *Gateway) resolveMediaID(ctx context.Context, p project.Principal, pid, id string) (project.ContentVersion, error) {
	var v project.ContentVersion
	if !validMediaID(id) || !project.ValidID(pid) {
		return v, project.ErrInvalid
	}
	client := DesktopArtifact{gateway: g}
	if err := client.projectJSON(ctx, p, "POST", "/v2/artifacts/media/resolve", pid, map[string]string{"project_id": pid, "artifact_id": id}, &v); err != nil {
		return v, err
	}
	if !v.ContentRef.Valid() || !validDesktopReadVersion(v, v.ContentRef, p.OrganizationID) || v.Source.ProjectID != pid || "vfa1_"+v.VersionID != id {
		return project.ContentVersion{}, project.ErrDependency
	}
	return v, nil
}

// PublishedMedia resolves the immutable version for a server-owned content
// handle. A later GET separately checks current revision membership.
func (g *Gateway) PublishedMedia(ctx context.Context, p project.Principal, a project.Access, id string) (project.ContentVersion, int, error) {
	if !p.Valid() {
		return project.ContentVersion{}, 403, project.ErrForbidden
	}
	if a.WorldDraftID != "" {
		if !project.ValidID(a.WorldDraftRevisionID) || a != (project.Access{WorldDraftID: a.WorldDraftID, WorldDraftRevisionID: a.WorldDraftRevisionID}) {
			return project.ContentVersion{}, 400, project.ErrInvalid
		}
		v, status, err := g.resolveDraftVersion(ctx, p, a.WorldDraftID, id)
		if err != nil {
			return project.ContentVersion{}, status, err
		}
		if status, err = g.checkDraftMedia(ctx, p, a, &v.ContentRef); err != nil {
			return project.ContentVersion{}, status, err
		}
		return v, 200, nil
	}
	if !project.ValidID(a.RevisionID) || !project.ValidID(a.ProjectID) || a != (project.Access{ProjectID: a.ProjectID, RevisionID: a.RevisionID}) || !validMediaID(id) {
		return project.ContentVersion{}, 400, project.ErrInvalid
	}
	v, err := g.resolveMediaID(ctx, p, a.ProjectID, id)
	if err != nil {
		status, _ := desktopArtifactHTTPError(err)
		return project.ContentVersion{}, status, err
	}
	if status, err := g.checkPublishedContent(ctx, p, a, v.ContentRef); err != nil {
		return project.ContentVersion{}, status, err
	}
	return v, 200, nil
}

func (g *Gateway) callMediaArtifact(ctx context.Context, p project.Principal, name string, args map[string]any, header string, quote map[string]any) (any, int, error) {
	return g.callMediaArtifactPinned(ctx, p, name, args, header, quote, "", "")
}

func (g *Gateway) callMediaArtifactPinned(ctx context.Context, p project.Principal, name string, args map[string]any, header string, quote map[string]any, version, digest string) (any, int, error) {
	rpcName, rpcArgs := name, args
	if quote != nil {
		rpcName, rpcArgs = "artifact.budget", quote
	}
	if draft, exists := args["world_draft_id"]; exists {
		did, _ := draft.(string)
		_, hasProject := args["project_id"]
		if header != "" || hasProject || !project.ValidID(did) {
			return nil, 400, project.ErrInvalid
		}
		a := project.Access{WorldDraftID: did}
		var ref *project.ContentRef
		if name == "artifact.read" {
			id, _ := args["artifact_id"].(string)
			a.WorldDraftRevisionID, _ = args["world_draft_revision_id"].(string)
			if !project.ValidID(a.WorldDraftRevisionID) || len(args) != 4 || (args["mode"] != "metadata" && args["mode"] != "download") {
				return nil, 400, project.ErrInvalid
			}
			if quote != nil {
				r, status, err := g.mediaBudgetRef(ctx, p, a, id)
				if err != nil {
					return nil, status, err
				}
				ref = &r
			} else {
				v, status, err := g.resolveDraftVersion(ctx, p, did, id)
				if err != nil {
					return nil, status, err
				}
				ref = &v.ContentRef
			}
		}
		return g.callDraftArtifact(ctx, p, a, ref, rpcName, rpcArgs, version, digest)
	}
	pid, _ := args["project_id"].(string)
	if !project.ValidID(pid) || header != "" && header != pid {
		return nil, 400, project.ErrInvalid
	}
	var recheck func() (int, error)
	if name == "artifact.read" {
		id, _ := args["artifact_id"].(string)
		rev, _ := args["revision_id"].(string)
		if !validMediaID(id) || !project.ValidID(rev) || len(args) != 4 || (args["mode"] != "metadata" && args["mode"] != "download") {
			return nil, 400, project.ErrInvalid
		}
		a := project.Access{ProjectID: pid, RevisionID: rev}
		var ref project.ContentRef
		if quote != nil {
			r, status, err := g.mediaBudgetRef(ctx, p, a, id)
			if err != nil {
				return nil, status, err
			}
			ref = r
			if status, err := g.checkPublishedContent(ctx, p, a, ref); err != nil {
				return nil, status, err
			}
		} else {
			v, status, err := g.PublishedMedia(ctx, p, a, id)
			if err != nil {
				return nil, status, err
			}
			ref = v.ContentRef
		}
		recheck = func() (int, error) { return g.checkPublishedContent(ctx, p, a, ref) }
	} else {
		recheck = func() (int, error) {
			if quote != nil {
				return g.budgetWriteAccess(ctx, p, pid)
			}
			_, status, err := g.writableProject(ctx, p, pid)
			return status, err
		}
		if status, err := recheck(); err != nil {
			return nil, status, err
		}
	}
	result, status, err := g.callPinned(ctx, rpcName, rpcArgs, map[string]string{"X-Project-Id": pid, "X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID}, version, digest)
	if err == nil && status >= 200 && status < 300 {
		if code, e := recheck(); e != nil {
			return nil, code, e
		}
	}
	return result, status, err
}

func (d *DesktopArtifact) mediaTool(ctx context.Context, a *desktopconnection.CredentialAuthorization, name string, args []byte) (any, error) {
	var req struct {
		ProjectID  string `json:"project_id"`
		RevisionID string `json:"revision_id,omitempty"`
		ArtifactID string `json:"artifact_id,omitempty"`
		Mode       string `json:"mode,omitempty"`
		WriteID    string `json:"write_id,omitempty"`
		UploadID   string `json:"upload_id,omitempty"`
		SHA256     string `json:"sha256,omitempty"`
		MIME       string `json:"mime,omitempty"`
		Size       int64  `json:"size,omitempty"`
	}
	if strictjson.Decode(bytes.NewReader(args), 16<<10, &req) != nil || !project.ValidID(req.ProjectID) {
		return nil, project.ErrInvalid
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(args, &fields) != nil {
		return nil, project.ErrInvalid
	}
	pid, p := req.ProjectID, a.Principal()
	if name == "artifact.read" {
		if len(fields) != 4 || !project.ValidID(req.RevisionID) || (req.Mode != "metadata" && req.Mode != "download") {
			return nil, project.ErrInvalid
		}
		v, err := d.gateway.resolveMediaID(ctx, p, pid, req.ArtifactID)
		if err != nil {
			return nil, err
		}
		if v.StoreID != d.storeID {
			return nil, project.ErrForbidden
		}
		access := project.Access{ProjectID: pid, RevisionID: req.RevisionID}
		if err = d.authorizeProjectRead(ctx, a, access, v.ContentRef); err != nil {
			return nil, err
		}
		out := mediaFromVersion(v)
		if req.Mode == "download" {
			out.ContentPath = "/v2/artifacts/" + v.VersionID + "/content?" + desktopArtifactQuery(v.ContentRef, access).Encode()
		}
		return out, nil
	}
	if name == "artifact.lookup" {
		if !(len(fields) == 2 && validMediaID(req.ArtifactID) || len(fields) == 3 && projectTransferSHA(req.SHA256) && req.Size > 0) {
			return nil, project.ErrInvalid
		}
		if _, err := d.projectWriteSnapshot(ctx, a, pid); err != nil {
			return nil, err
		}
		var out mediaReceipt
		if err := d.projectJSON(ctx, p, "POST", "/v2/artifacts/media/lookup", pid, json.RawMessage(args), &out); err != nil {
			return nil, err
		}
		if _, err := d.projectWriteSnapshot(ctx, a, pid); err != nil {
			return nil, err
		}
		if !out.validLookup(req.ArtifactID, req.SHA256, req.Size) {
			return nil, project.ErrDependency
		}
		return out, nil
	}
	if req.Mode == "commit_media" {
		if len(fields) != 3 || !project.ValidID(req.UploadID) {
			return nil, project.ErrInvalid
		}
		u, err := d.registry.ResolveUpload(ctx, a, req.UploadID)
		if err != nil {
			return nil, err
		}
		if u.Intent.ProjectID != pid {
			return nil, project.ErrForbidden
		}
		return d.commitRegisteredMedia(ctx, a, u)
	}
	if len(fields) != 6 || req.Mode != "prepare_media" || !artifactMediaMIME(req.MIME) || req.Size <= 0 {
		return nil, project.ErrInvalid
	}
	i, _, err := d.resolveWriteIntent(ctx, a, project.Source{Kind: "user_import", ProjectID: pid}, req.WriteID, req.SHA256, req.Size, "", req.MIME)
	if err != nil {
		return nil, err
	}
	u, err := d.registry.Begin(ctx, a, i)
	if err != nil {
		return nil, err
	}
	if u.State == "completed" {
		return d.commitRegisteredMedia(ctx, a, u)
	}
	var out mediaReceipt
	if err = d.projectJSON(ctx, p, "POST", "/v2/artifacts/media/prepare", pid, json.RawMessage(args), &out); err != nil {
		return nil, err
	}
	if out.Status == "pending" || out.Status == "hit" || out.Status == "ambiguous" {
		if out.Status == "pending" && out != (mediaReceipt{Status: "pending"}) || out.Status != "pending" && !out.validLookup("", req.SHA256, req.Size) {
			return nil, project.ErrDependency
		}
		if _, err = d.projectWriteSnapshot(ctx, a, pid); err != nil {
			return nil, err
		}
		return out, nil
	}
	if !project.ValidID(out.UploadID) || (out.Status != "ready" && out.Status != "prepared") {
		return nil, project.ErrDependency
	}
	var upload DesktopUpload
	if err = d.json(ctx, p, "GET", "/v2/artifacts/uploads/"+out.UploadID, nil, &upload); err != nil {
		return nil, err
	}
	if !upload.valid() || upload.UploadID != out.UploadID || out.Status == "prepared" && out.ContentPath != upload.ContentPath {
		return nil, project.ErrDependency
	}
	ref := project.ContentRef{StoreID: d.storeID, ArtifactID: upload.ArtifactID, VersionID: upload.VersionID}
	if u.UploadID != "" {
		if !upload.matches(u) {
			return nil, project.ErrDependency
		}
		if _, err = d.projectWriteSnapshot(ctx, a, pid); err != nil {
			return nil, err
		}
	} else if _, err = d.registry.BindPrepared(ctx, a, u.RegistrationID, u.Revision, upload.UploadID, ref); err != nil {
		return nil, err
	}
	result := mediaReceipt{Status: out.Status, UploadID: upload.UploadID}
	if result.Status == "prepared" {
		result.ContentPath = upload.ContentPath
	}
	return result, nil
}

func artifactMediaMIME(value string) bool {
	kind, _, _ := strings.Cut(strings.ToLower(value), "/")
	return (kind == "image" || kind == "video" || kind == "audio" || kind == "model") && artifactMIME(value)
}

func (d *DesktopArtifact) commitRegisteredMedia(ctx context.Context, a *desktopconnection.CredentialAuthorization, u desktopconnection.UploadRegistration) (mediaReceipt, error) {
	var err error
	if u.State == "prepared" {
		u, err = d.registry.StartUploading(ctx, a, u.RegistrationID, u.Revision)
		if err != nil {
			return mediaReceipt{}, err
		}
	}
	hit, err := d.stationMediaReceipt(ctx, a.Principal(), u)
	if err != nil {
		return mediaReceipt{}, err
	}
	if u.State == "completed" {
		_, err = d.registry.ResolveCompleted(ctx, a, *u.ContentRef)
	} else {
		_, err = d.registry.Complete(ctx, a, u.RegistrationID, u.Revision)
	}
	if err != nil {
		return mediaReceipt{}, err
	}
	return hit, nil
}

// Only Station can distinguish a registered media claim from an ordinary
// import. Never fall back to a generic commit, even after a lost response.
func (d *DesktopArtifact) stationMediaReceipt(ctx context.Context, p project.Principal, u desktopconnection.UploadRegistration) (mediaReceipt, error) {
	if u.ContentRef == nil || !u.ContentRef.Valid() || u.ContentRef.StoreID != d.storeID {
		return mediaReceipt{}, project.ErrDependency
	}
	pid, id := u.Intent.ProjectID, "vfa1_"+u.ContentRef.VersionID
	var receipt mediaReceipt
	if u.State != "completed" {
		var result struct {
			IsError *bool           `json:"isError"`
			Data    json.RawMessage `json:"structuredContent"`
		}
		args := map[string]any{"mode": "commit_media", "project_id": pid, "upload_id": u.UploadID}
		headers := map[string]string{"X-Project-Id": pid, "X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID, "X-Request-Id": p.RequestID}
		out, status, err := d.gateway.callPinned(ctx, "artifact.write", args, headers, "", "")
		if err != nil || status != 200 {
			return mediaReceipt{}, project.ErrDependency
		}
		raw, err := json.Marshal(out)
		if err != nil || json.Unmarshal(raw, &result) != nil || result.IsError == nil {
			return mediaReceipt{}, project.ErrDependency
		}
		if *result.IsError {
			var failure struct {
				Code      string `json:"code"`
				RequestID string `json:"request_id"`
			}
			if json.Unmarshal(result.Data, &failure) != nil || failure.RequestID != p.RequestID {
				return mediaReceipt{}, project.ErrDependency
			}
			switch failure.Code {
			case "PERMISSION_DENIED":
				return mediaReceipt{}, project.ErrForbidden
			case "NOT_FOUND":
				return mediaReceipt{}, project.ErrNotFound
			case "CONTENT_NOT_READY":
				return mediaReceipt{}, project.ErrNotReady
			case "IDEMPOTENCY_CONFLICT":
				return mediaReceipt{}, project.ErrIdempotency
			case "INVALID_ARGUMENT":
				return mediaReceipt{}, project.ErrInvalid
			}
			return mediaReceipt{}, project.ErrDependency
		}
		if strictjson.Decode(bytes.NewReader(result.Data), 16<<10, &receipt) != nil || !receipt.validLookup(id, "", 0) {
			return mediaReceipt{}, project.ErrDependency
		}
	}
	v, err := d.gateway.resolveMediaID(ctx, p, pid, id)
	if err != nil {
		return mediaReceipt{}, err
	}
	hit := mediaFromVersion(v)
	if !validDesktopArtifactVersion(v, u, d.storeID) || v.Source.Kind != "user_import" || !hit.validLookup(id, "", 0) || u.State != "completed" && receipt != hit {
		return mediaReceipt{}, project.ErrDependency
	}
	return hit, nil
}

func (r mediaReceipt) validLookup(id, hash string, size int64) bool {
	if r.Status == "miss" || r.Status == "ambiguous" {
		return id == "" && r == (mediaReceipt{Status: r.Status})
	}
	return r.Status == "hit" && validMediaID(r.ArtifactID) && projectTransferSHA(r.SHA256) && r.Size > 0 && artifactMediaMIME(r.MIME) && r.UploadID == "" && r.ContentPath == "" &&
		(id != "" && r.ArtifactID == id || id == "" && r.SHA256 == hash && r.Size == size)
}

// bindVoiceDraft only converts explicitly marked offline candidates. Existing
// profiles and unrelated JSON retain their exact bytes and write digest.
func (g *Gateway) bindVoiceDraft(ctx context.Context, p project.Principal, desktop *DesktopArtifact, auth *desktopconnection.CredentialAuthorization, pid, mime, text string) (string, error) {
	if mime != "application/json" || len(text) > desktopArtifactTextLimit {
		return text, nil
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &fields) != nil || fields["pending_voice_binding"] == nil {
		return text, nil
	}
	var draft struct {
		Binding struct {
			ProjectID  string `json:"project_id"`
			RevisionID string `json:"revision_id"`
		} `json:"pending_voice_binding"`
		Schema    int    `json:"schema_version"`
		Engine    string `json:"engine"`
		Voice     string `json:"voice_id"`
		Label     string `json:"label"`
		Manifest  string `json:"model_manifest_sha256"`
		State     string `json:"candidate_state"`
		Review    string `json:"listening_review"`
		Reference struct {
			ID   string `json:"artifact_id"`
			Hash string `json:"sha256"`
		} `json:"reference"`
	}
	if strictjson.Decode(strings.NewReader(text), desktopArtifactTextLimit, &draft) != nil || draft.Schema != 1 || draft.Engine != "indextts2" || draft.State != "candidate" || draft.Review != "pending" || draft.Binding.ProjectID != pid || !project.ValidID(draft.Binding.RevisionID) || !projectTransferSHA(draft.Manifest) || !projectTransferSHA(draft.Reference.Hash) || draft.Voice == "" {
		return "", project.ErrInvalid
	}
	v, err := g.resolveMediaID(ctx, p, pid, draft.Reference.ID)
	if err != nil {
		return "", err
	}
	access := project.Access{ProjectID: pid, RevisionID: draft.Binding.RevisionID}
	if desktop != nil {
		if v.StoreID != desktop.storeID {
			return "", project.ErrForbidden
		}
		err = desktop.authorizeProjectRead(ctx, auth, access, v.ContentRef)
	} else {
		_, err = g.checkPublishedContent(ctx, p, access, v.ContentRef)
	}
	if err != nil {
		return "", err
	}
	if v.SHA256 != draft.Reference.Hash || (v.MIME != "audio/wav" && v.MIME != "audio/x-wav") {
		return "", project.ErrInvalid
	}
	delete(fields, "pending_voice_binding")
	fields["reference"], err = json.Marshal(map[string]any{"content_ref": v.ContentRef, "sha256": v.SHA256})
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(fields)
	if err != nil || len(b) > desktopArtifactTextLimit {
		return "", project.ErrInvalid
	}
	return string(b), nil
}

func validCreationAudio(audio map[string]any) bool {
	value := func(key string) string { v, _ := audio[key].(string); return v }
	if !validMediaID(value("artifact_id")) || !project.ValidID(value("commit_id")) || !project.ValidID(value("expected_revision_id")) || !projectTransferSHA(value("sha256")) {
		return false
	}
	switch value("kind") {
	case "emotion":
		return len(audio) == 5
	case "voice":
		return len(audio) == 8 && strings.TrimSpace(value("label")) != "" && utf8.RuneCountInString(value("label")) <= 64 && !inlineMedia.MatchString(value("label")) && (value("engine") == "indextts2" || value("engine") == "cosyvoice3") && projectTransferSHA(value("model_manifest_sha256"))
	}
	return false
}
