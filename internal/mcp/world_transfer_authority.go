package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/desktopconnection"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

type WorldTransferTarget struct {
	Kind            string `json:"kind"`
	AssetID         string `json:"asset_id,omitempty"`
	AssetVersionID  string `json:"asset_version_id,omitempty"`
	DraftID         string `json:"draft_id,omitempty"`
	DraftRevisionID string `json:"draft_revision_id,omitempty"`
}

type WorldTransferRequest struct {
	Action     string              `json:"action"`
	Target     WorldTransferTarget `json:"target"`
	ContentRef project.ContentRef  `json:"content_ref"`
}

func validWorldTransfer(r WorldTransferRequest) bool {
	if r.Action != "read" || !r.ContentRef.Valid() {
		return false
	}
	switch t := r.Target; t.Kind {
	case "world_asset":
		return project.ValidID(t.AssetID) && project.ValidID(t.AssetVersionID) && t.DraftID == "" && t.DraftRevisionID == ""
	case "world_draft":
		return project.ValidID(t.DraftID) && project.ValidID(t.DraftRevisionID) && t.AssetID == "" && t.AssetVersionID == ""
	}
	return false
}

// AuthorizeWorldTransfer consumes current World-owned permission facts. It is
// not an identity resolver or an Artifact callback; no success is cached.
func (g *Gateway) AuthorizeWorldTransfer(ctx context.Context, p project.Principal, input WorldTransferRequest) (string, error) {
	if !p.Valid() {
		return "", project.ErrForbidden
	}
	if !validWorldTransfer(input) {
		return "", project.ErrInvalid
	}
	if g == nil || g.httpClient == nil {
		return "", project.ErrDependency
	}
	origin, ok := g.BusinessEndpoint("world")
	if !ok {
		return "", project.ErrDependency
	}
	token := g.resolveToken("world")
	if len(token) < 32 || strings.ContainsAny(token, " \r\n\t") {
		return "", project.ErrDependency
	}
	raw, err := json.Marshal(input)
	if err != nil || len(raw) > 16<<10 {
		return "", project.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "POST", origin+"/internal/v1/world/authorize_transfer", bytes.NewReader(raw))
	if err != nil {
		return "", project.ErrDependency
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-User-Id", p.SubjectID)
	req.Header.Set("X-Organization-Id", p.OrganizationID)
	req.Header.Set("X-Request-Id", p.RequestID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	client := &http.Client{Transport: g.httpClient.Transport, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return "", project.ErrDependency
	}
	defer resp.Body.Close()
	if resp.ContentLength > 16<<10 || resp.Uncompressed || len(resp.Header.Values("Content-Encoding")) != 0 || len(resp.Header.Values("Content-Type")) != 1 || resp.Header.Get("Content-Type") != "application/json" {
		return "", project.ErrDependency
	}
	if resp.StatusCode != 200 {
		var failure struct {
			Code string `json:"code"`
		}
		if strictjson.Decode(resp.Body, 16<<10, &failure) != nil {
			return "", project.ErrDependency
		}
		switch {
		case resp.StatusCode == 403 && failure.Code == "forbidden":
			return "", project.ErrForbidden
		case resp.StatusCode == 400 && failure.Code == "invalid_argument":
			return "", project.ErrInvalid
		default:
			return "", project.ErrDependency
		}
	}
	var out struct {
		Allowed  bool                `json:"allowed"`
		Action   string              `json:"action"`
		Target   WorldTransferTarget `json:"target"`
		Ref      project.ContentRef  `json:"content_ref"`
		Revision string              `json:"authorization_revision"`
	}
	if strictjson.Decode(resp.Body, 16<<10, &out) != nil || !out.Allowed || out.Action != input.Action || out.Target != input.Target || out.Ref != input.ContentRef || !projectTransferSHA(out.Revision) {
		return "", project.ErrDependency
	}
	return out.Revision, nil
}

func worldTransferAccess(access project.Access, ref project.ContentRef) (WorldTransferRequest, error) {
	var target WorldTransferTarget
	switch {
	case access.AssetID != "":
		if access != (project.Access{AssetID: access.AssetID, AssetVersionID: access.AssetVersionID}) {
			return WorldTransferRequest{}, project.ErrInvalid
		}
		target = WorldTransferTarget{Kind: "world_asset", AssetID: access.AssetID, AssetVersionID: access.AssetVersionID}
	case access.WorldDraftID != "":
		if access != (project.Access{WorldDraftID: access.WorldDraftID, WorldDraftRevisionID: access.WorldDraftRevisionID}) {
			return WorldTransferRequest{}, project.ErrInvalid
		}
		target = WorldTransferTarget{Kind: "world_draft", DraftID: access.WorldDraftID, DraftRevisionID: access.WorldDraftRevisionID}
	default:
		return WorldTransferRequest{}, project.ErrInvalid
	}
	r := WorldTransferRequest{"read", target, ref}
	if !validWorldTransfer(r) {
		return WorldTransferRequest{}, project.ErrInvalid
	}
	return r, nil
}

func (d *DesktopArtifact) authorizeWorldRead(ctx context.Context, a *desktopconnection.CredentialAuthorization, access project.Access, ref project.ContentRef) error {
	r, err := worldTransferAccess(access, ref)
	if err != nil {
		return err
	}
	if err = d.registry.CheckRequest(ctx, a); err != nil {
		return err
	}
	if _, err = d.gateway.AuthorizeWorldTransfer(ctx, a.Principal(), r); err != nil {
		return err
	}
	return d.registry.CheckRequest(ctx, a)
}
