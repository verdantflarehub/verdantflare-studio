package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"unicode/utf8"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

const desktopArtifactTextLimit = 1 << 20
const desktopArtifactArgsLimit = 6*desktopArtifactTextLimit + (16 << 10)

func desktopArtifactTextMIME(raw string) bool {
	mt, params, e := mime.ParseMediaType(raw)
	return artifactMIME(raw) && e == nil && (params["charset"] == "" || strings.EqualFold(params["charset"], "utf-8")) &&
		(strings.HasPrefix(mt, "text/") || mt == "application/json" || strings.HasSuffix(mt, "+json"))
}

// Tool consumes the original Artifact arguments, using only this request's
// opaque credential authorization. It is not itself a public MCP handler.
func (d *DesktopArtifact) Tool(ctx context.Context, a *desktopconnection.CredentialAuthorization, name string, args []byte) (any, error) {
	if name == "artifact.delete" {
		return nil, project.ErrForbidden
	}
	if name != "artifact.write" && name != "artifact.read" && name != "artifact.lookup" {
		return nil, project.ErrInvalid
	}
	if len(args) > desktopArtifactArgsLimit {
		return nil, project.ErrInvalid
	}
	if e := d.registry.CheckRequest(ctx, a); e != nil {
		return nil, e
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(args, &fields) != nil {
		return nil, project.ErrInvalid
	}
	var mode string
	_ = json.Unmarshal(fields["mode"], &mode)
	if name == "artifact.lookup" || name == "artifact.write" && (mode == "prepare_media" || mode == "commit_media") || name == "artifact.read" && fields["artifact_id"] != nil {
		return d.mediaTool(ctx, a, name, args)
	}
	if name == "artifact.write" {
		return d.writeTool(ctx, a, args)
	}
	return d.readTool(ctx, a, args)
}

func (d *DesktopArtifact) writeTool(ctx context.Context, a *desktopconnection.CredentialAuthorization, args []byte) (any, error) {
	var mode struct {
		Mode string `json:"mode"`
	}
	// The complete selected shape is checked below, including duplicates and
	// case-sensitive names; this preliminary selector conveys no authority.
	if json.Unmarshal(args, &mode) != nil {
		return nil, project.ErrInvalid
	}
	switch mode.Mode {
	case "text", "prepare":
		var in struct {
			Mode       string         `json:"mode"`
			WriteID    string         `json:"write_id"`
			ArtifactID string         `json:"artifact_id,omitempty"`
			Source     project.Source `json:"source"`
			MIME       string         `json:"mime"`
			Text       string         `json:"text"`
		}
		var prepare struct {
			Mode       string         `json:"mode"`
			WriteID    string         `json:"write_id"`
			ArtifactID string         `json:"artifact_id,omitempty"`
			Source     project.Source `json:"source"`
			MIME       string         `json:"mime"`
			SHA256     string         `json:"sha256"`
			Size       int64          `json:"size"`
		}
		var hash string
		var size int64
		if mode.Mode == "text" {
			if strictjson.Decode(bytes.NewReader(args), desktopArtifactArgsLimit, &in) != nil || !desktopArtifactTextMIME(in.MIME) || len(in.Text) > desktopArtifactTextLimit || !utf8.ValidString(in.Text) {
				return nil, project.ErrInvalid
			}
			bound, err := d.gateway.bindVoiceDraft(ctx, a.Principal(), d, a, in.Source.ProjectID, in.MIME, in.Text)
			if err != nil {
				return nil, err
			}
			in.Text = bound
			sum := sha256.Sum256([]byte(in.Text))
			hash, size = hex.EncodeToString(sum[:]), int64(len(in.Text))
		} else {
			if strictjson.Decode(bytes.NewReader(args), 16<<10, &prepare) != nil || !artifactMIME(prepare.MIME) {
				return nil, project.ErrInvalid
			}
			in.WriteID, in.ArtifactID, in.Source, in.MIME = prepare.WriteID, prepare.ArtifactID, prepare.Source, prepare.MIME
			hash, size = prepare.SHA256, prepare.Size
		}
		i, prior, e := d.resolveWriteIntent(ctx, a, in.Source, in.WriteID, hash, size, in.ArtifactID, in.MIME)
		if e != nil {
			return nil, e
		}
		u, e := d.prepare(ctx, a, i, in.Source.Kind, in.MIME, prior)
		if e != nil {
			return nil, e
		}
		if mode.Mode == "prepare" {
			return map[string]any{"upload": u}, nil
		}
		if u.State != "committed" {
			if _, e = d.Put(ctx, a, u.UploadID, strings.NewReader(in.Text), size); e != nil {
				return nil, e
			}
		}
		v, e := d.Commit(ctx, a, u.UploadID)
		if e != nil {
			return nil, e
		}
		return map[string]any{"version": v}, nil
	case "commit", "status":
		var in struct {
			Mode     string `json:"mode"`
			UploadID string `json:"upload_id"`
		}
		if strictjson.Decode(bytes.NewReader(args), 16<<10, &in) != nil || !project.ValidID(in.UploadID) {
			return nil, project.ErrInvalid
		}
		if in.Mode == "status" {
			u, e := d.Status(ctx, a, in.UploadID)
			if e != nil {
				return nil, e
			}
			return map[string]any{"upload": u}, nil
		}
		v, e := d.Commit(ctx, a, in.UploadID)
		if e != nil {
			return nil, e
		}
		return map[string]any{"version": v}, nil
	default:
		return nil, project.ErrInvalid
	}
}

func desktopArtifactQuery(ref project.ContentRef, access project.Access) url.Values {
	q := url.Values{"store_id": {ref.StoreID}, "artifact_id": {ref.ArtifactID}}
	if access.ProjectID != "" {
		q.Set("project_id", access.ProjectID)
		q.Set("project_revision_id", access.RevisionID)
	}
	if access.AssetID != "" {
		q.Set("asset_id", access.AssetID)
		q.Set("asset_version_id", access.AssetVersionID)
	}
	if access.WorldDraftID != "" {
		q.Set("world_draft_id", access.WorldDraftID)
		q.Set("world_draft_revision_id", access.WorldDraftRevisionID)
	}
	return q
}

func (d *DesktopArtifact) authorizeRead(ctx context.Context, a *desktopconnection.CredentialAuthorization, ref project.ContentRef, access project.Access) error {
	if access == (project.Access{}) {
		_, e := d.registry.ResolveCompleted(ctx, a, ref)
		return e
	}
	if access.AssetID != "" || access.WorldDraftID != "" {
		return d.authorizeWorldRead(ctx, a, access, ref)
	}
	return d.authorizeProjectRead(ctx, a, access, ref)
}

func validDesktopReadVersion(v project.ContentVersion, ref project.ContentRef, org string) bool {
	return v.SchemaVersion == 2 && v.ContentRef == ref && v.OrganizationID == org && project.ValidID(v.CreatedBy) &&
		projectTransferSHA(v.SHA256) && v.Size >= 0 && v.Size <= 1<<30 && v.VersionNo > 0 && !v.CreatedAt.IsZero() && artifactMIME(v.MIME)
}

// Metadata repeats the actual domain read check for explicit access. The
// no-access path is deliberately limited to this connection's completed upload.
func (d *DesktopArtifact) Metadata(ctx context.Context, a *desktopconnection.CredentialAuthorization, ref project.ContentRef, access project.Access) (project.ContentVersion, error) {
	if !ref.Valid() {
		return project.ContentVersion{}, project.ErrInvalid
	}
	if access == (project.Access{}) {
		u, e := d.registry.ResolveCompleted(ctx, a, ref)
		if e != nil {
			return project.ContentVersion{}, e
		}
		return d.completedMetadata(ctx, a, u)
	}
	if e := d.authorizeRead(ctx, a, ref, access); e != nil {
		return project.ContentVersion{}, e
	}
	var v project.ContentVersion
	if e := d.json(ctx, a.Principal(), "GET", "/v2/artifacts/"+ref.VersionID+"?"+desktopArtifactQuery(ref, access).Encode(), nil, &v); e != nil {
		return project.ContentVersion{}, e
	}
	if !validDesktopReadVersion(v, ref, a.Principal().OrganizationID) {
		return project.ContentVersion{}, project.ErrDependency
	}
	if e := d.authorizeRead(ctx, a, ref, access); e != nil {
		return project.ContentVersion{}, e
	}
	return v, nil
}

// Desktop credentials have their own completed-upload registry and transfer
// authorities. Keep the authorization adjacent to the GET and preserve its
// exact scope instead of reinterpreting it as a dashboard request.
func (d *DesktopArtifact) openAuthorizedContent(ctx context.Context, a *desktopconnection.CredentialAuthorization, ref project.ContentRef, access project.Access) (*http.Response, int, error) {
	if err := d.authorizeRead(ctx, a, ref, access); err != nil {
		return nil, 0, err
	}
	var resp *http.Response
	var status int
	var err error
	if access == (project.Access{}) {
		resp, status, err = d.gateway.readCompletedUpload(ctx, a.Principal(), ref)
	} else {
		resp, status, err = d.gateway.transfer(ctx, a.Principal(), "GET", "/v2/artifacts/"+ref.VersionID+"/content", desktopArtifactQuery(ref, access).Encode(), nil, 0, "", "")
	}
	if err != nil {
		return nil, status, project.ErrDependency
	}
	return resp, status, nil
}

func (d *DesktopArtifact) readText(ctx context.Context, a *desktopconnection.CredentialAuthorization, v project.ContentVersion, access project.Access) ([]byte, error) {
	if v.Size > desktopArtifactTextLimit || !desktopArtifactTextMIME(v.MIME) {
		return nil, project.ErrInvalid
	}
	resp, status, e := d.openAuthorizedContent(ctx, a, v.ContentRef, access)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if status != 200 || resp.ContentLength != v.Size || resp.Uncompressed || len(resp.Header.Values("Content-Encoding")) != 0 {
		return nil, project.ErrDependency
	}
	b, e := io.ReadAll(io.LimitReader(resp.Body, desktopArtifactTextLimit+1))
	if e != nil || int64(len(b)) != v.Size || !utf8.Valid(b) {
		return nil, project.ErrDependency
	}
	sum := sha256.Sum256(b)
	if hex.EncodeToString(sum[:]) != v.SHA256 {
		return nil, project.ErrDependency
	}
	if e := d.authorizeRead(ctx, a, v.ContentRef, access); e != nil {
		return nil, e
	}
	return b, nil
}

func (d *DesktopArtifact) readTool(ctx context.Context, a *desktopconnection.CredentialAuthorization, args []byte) (any, error) {
	var in struct {
		Mode   string             `json:"mode"`
		Ref    project.ContentRef `json:"content_ref"`
		Access *project.Access    `json:"access,omitempty"`
	}
	if strictjson.Decode(bytes.NewReader(args), 16<<10, &in) != nil || !in.Ref.Valid() || (in.Mode != "metadata" && in.Mode != "text" && in.Mode != "download") {
		return nil, project.ErrInvalid
	}
	access := project.Access{}
	if in.Access != nil {
		access = *in.Access
	}
	v, e := d.Metadata(ctx, a, in.Ref, access)
	if e != nil {
		return nil, e
	}
	out := map[string]any{"mode": in.Mode, "version": v}
	if in.Mode == "text" {
		b, e := d.readText(ctx, a, v, access)
		if e != nil {
			return nil, e
		}
		out["text"] = string(b)
	}
	if in.Mode == "download" {
		out["content_path"] = "/v2/artifacts/" + v.VersionID + "/content?" + desktopArtifactQuery(v.ContentRef, access).Encode()
	}
	return out, nil
}

func (d *DesktopArtifact) quote(ctx context.Context, a *desktopconnection.CredentialAuthorization, envelope map[string]any, version, digest string) (any, int, error) {
	if err := d.registry.CheckRequest(ctx, a); err != nil {
		return nil, 403, err
	}
	target, _ := envelope["tool"].(string)
	args, _ := envelope["arguments"].(map[string]any)
	if isMediaArtifactCall(target, args) {
		if _, ok := args["world_draft_id"]; ok {
			return nil, 403, project.ErrForbidden
		}
		if _, ok := args["world_draft_revision_id"]; ok {
			return nil, 403, project.ErrForbidden
		}
	}
	if target == "artifact.write" {
		switch args["mode"] {
		case "commit", "status", "commit_media":
			id, _ := args["upload_id"].(string)
			if !project.ValidID(id) {
				return nil, 400, project.ErrInvalid
			}
			u, err := d.registry.ResolveUpload(ctx, a, id)
			if err != nil {
				return nil, 403, err
			}
			if args["mode"] == "commit_media" && u.Intent.ProjectID != args["project_id"] {
				return nil, 403, project.ErrForbidden
			}
		case "prepare", "text":
			source, _ := args["source"].(map[string]any)
			if _, ok := source["world_draft_id"]; ok {
				return nil, 403, project.ErrForbidden
			}
		}
	}
	return d.gateway.callArtifactBudgetPinned(ctx, a.Principal(), envelope, "", version, digest)
}
