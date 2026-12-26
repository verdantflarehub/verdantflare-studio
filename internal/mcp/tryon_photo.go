package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

type photoBinding struct {
	Status     string `json:"status"`
	ArtifactID string `json:"artifact_id"`
	ProjectID  string `json:"project_id"`
	ConsentID  string `json:"consent_id"`
	DeletionID string `json:"deletion_id"`
	SHA256     string `json:"sha256"`
	MIME       string `json:"mime"`
	Size       int64  `json:"size"`
}

// Re-resolve the binding on each PUT. The browser supplies neither an
// upstream endpoint nor a scoped credential or a service-issued photo ID.
func (g *Gateway) TryOnPhoto(ctx context.Context, p project.Principal, in project.PhotoTransfer, body io.Reader, active func() bool) (string, int) {
	if !p.Valid() || !project.ValidID(in.ProjectID) || !project.ValidID(in.IntentID) || active == nil {
		return "", 403
	}
	op := "prepare"
	if !in.Consent {
		if body != nil || in != (project.PhotoTransfer{ProjectID: in.ProjectID, IntentID: in.IntentID}) {
			return "", 400
		}
		op = "revoke"
	} else if !project.ValidID(in.WriteID) || in.Size < 1 || in.Size > 20<<20 || len(in.SHA256) != 64 || strings.Trim(in.SHA256, "0123456789abcdef") != "" || (in.MIME != "image/png" && in.MIME != "image/jpeg" && in.MIME != "image/webp") {
		return "", 400
	}
	origin, ok := businessOrigin(os.Getenv("STUDIO_TRYON_PHOTO_URL"), true)
	token := strings.TrimSpace(os.Getenv("STUDIO_TRYON_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("TRYON_MCP_BEARER_TOKEN"))
	}
	if !ok || g.httpClient == nil || len(token) < 32 || strings.ContainsAny(token, " \r\n\t") {
		return "", 503
	}
	// Prepare can reserve a photo. Validate the upload route before causing
	// that side effect, but keep revocation available during upload outages.
	var upstream, upload string
	if in.Consent {
		endpoint, found := g.BusinessEndpoint("artifact")
		upstream, ok = businessOrigin(endpoint, true)
		upload = os.Getenv("STUDIO_ARTIFACT_PHOTO_TOKEN")
		if !found || !ok || len(upload) < 32 || strings.ContainsAny(upload, " \r\n\t") || upload == token || upload == g.resolveToken("artifact") {
			return "", 503
		}
	}
	client := http.Client{Transport: g.httpClient.Transport, Timeout: 60 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	send := func(req *http.Request, secret string, reply any) int {
		req.Header.Set("Authorization", "Bearer "+secret)
		req.Header.Set("X-User-Id", p.SubjectID)
		req.Header.Set("X-Organization-Id", p.OrganizationID)
		req.Header.Set("X-Request-Id", p.RequestID)
		req.Header.Set("Accept-Encoding", "identity")
		response, err := client.Do(req)
		if err != nil {
			return 503
		}
		defer response.Body.Close()
		switch response.StatusCode {
		case 401, 403, 404:
			return 403
		case 400, 409:
			return response.StatusCode
		}
		if response.StatusCode != 200 || response.Uncompressed || len(response.Header.Values("Content-Encoding")) > 0 || response.Header.Get("Content-Type") != "application/json" || strictjson.Decode(response.Body, 4096, reply) != nil {
			return 503
		}
		return 200
	}
	raw, _ := json.Marshal(in)
	req, err := http.NewRequestWithContext(ctx, "POST", origin+"/internal/tryon/photos/"+op, bytes.NewReader(raw))
	if err != nil {
		return "", 503
	}
	req.Header.Set("Content-Type", "application/json")
	if op == "revoke" {
		var result struct {
			Status string `json:"status"`
		}
		if status := send(req, token, &result); status != 200 {
			return "", status
		}
		if result.Status != "revoked" {
			return "", 503
		}
		return "", 200
	}
	var v photoBinding
	if status := send(req, token, &v); status != 200 {
		return "", status
	}
	if !validMediaID(v.ArtifactID) || !project.ValidID(v.ConsentID) || !project.ValidID(v.DeletionID) || v.ConsentID == v.DeletionID || v.ProjectID != in.ProjectID || v.SHA256 != in.SHA256 || v.Size != in.Size || v.MIME != in.MIME {
		return "", 503
	}
	if !active() {
		return "", 403
	}
	if v.Status == "hit" {
		return v.ArtifactID, 200
	}
	if v.Status != "prepared" {
		return "", 503
	}
	if body == nil {
		return "", 200
	}
	put, err := http.NewRequestWithContext(ctx, "PUT", upstream+"/v2/artifacts/tryon-photos/"+v.ArtifactID+"/content", io.LimitReader(body, in.Size))
	if err != nil {
		return "", 503
	}
	put.ContentLength = in.Size
	put.Header.Set("X-Project-Id", in.ProjectID)
	put.Header.Set("X-Consent-Id", v.ConsentID)
	put.Header.Set("X-Deletion-Id", v.DeletionID)
	put.Header.Set("Content-Type", in.MIME)
	var committed mediaReceipt
	if status := send(put, upload, &committed); status != 200 {
		return "", status
	}
	if committed != (mediaReceipt{Status: "hit", ArtifactID: v.ArtifactID, MIME: v.MIME, Size: v.Size, SHA256: v.SHA256}) {
		return "", 503
	}
	return v.ArtifactID, 200
}
