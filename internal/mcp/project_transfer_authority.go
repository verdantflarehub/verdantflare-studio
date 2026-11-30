package mcp

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

type ProjectTransferTarget struct {
	Kind       string `json:"kind"`
	ProjectID  string `json:"project_id"`
	RevisionID string `json:"revision_id"`
}

type ProjectTransferRequest struct {
	Action     string                `json:"action"`
	Target     ProjectTransferTarget `json:"target"`
	ContentRef *project.ContentRef   `json:"content_ref"`
	WriteID    string                `json:"write_id,omitempty"`
	SHA256     string                `json:"sha256,omitempty"`
	Size       *int64                `json:"size,omitempty"`
}

func projectTransferSHA(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == 32 && hex.EncodeToString(b) == s
}

func validProjectTransfer(r ProjectTransferRequest) bool {
	if r.Target.Kind != "project" || !project.ValidID(r.Target.ProjectID) || !project.ValidID(r.Target.RevisionID) || (r.ContentRef != nil && !r.ContentRef.Valid()) {
		return false
	}
	if r.Action == "read" {
		return r.ContentRef != nil && r.WriteID == "" && r.SHA256 == "" && r.Size == nil
	}
	return r.Action == "write" && project.ValidID(r.WriteID) && projectTransferSHA(r.SHA256) && r.Size != nil && *r.Size >= 0 && *r.Size <= 1<<30
}

// AuthorizeProjectTransfer is a per-request private service query, not an
// identity resolver. Its caller must obtain p from the current identity boundary
// and enforce Studio's upload registration before a write. Nothing calls
// Artifact or changes a permission here. No positive result is cached.
func (g *Gateway) AuthorizeProjectTransfer(ctx context.Context, p project.Principal, input ProjectTransferRequest) (string, error) {
	if !p.Valid() {
		return "", project.ErrForbidden
	}
	if !validProjectTransfer(input) {
		return "", project.ErrInvalid
	}
	if g == nil || g.httpClient == nil {
		return "", project.ErrDependency
	}
	origin, ok := g.BusinessEndpoint("project")
	if !ok {
		return "", project.ErrDependency
	}
	token := g.resolveToken("project")
	if len(token) < 32 {
		return "", project.ErrDependency
	}
	raw, e := json.Marshal(input)
	if e != nil || len(raw) > 16<<10 {
		return "", project.ErrInvalid
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "POST", origin+"/internal/v1/project/authorize_transfer", bytes.NewReader(raw))
	if e != nil {
		return "", project.ErrDependency
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-User-Id", p.SubjectID)
	req.Header.Set("X-Organization-Id", p.OrganizationID)
	req.Header.Set("X-Request-Id", p.RequestID)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept-Encoding", "identity")
	client := &http.Client{Transport: g.httpClient.Transport, Timeout: time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, e := client.Do(req)
	if e != nil {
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
		case resp.StatusCode == 409 && failure.Code == "conflict":
			return "", project.ErrConflict
		case resp.StatusCode == 400 && failure.Code == "invalid_argument":
			return "", project.ErrInvalid
		default:
			return "", project.ErrDependency
		}
	}
	// Only a new write may echo null content_ref. Decode that one value
	// separately, then strictly check the complete non-null reply envelope.
	body, e := strictjson.ReadValue(resp.Body, 16<<10)
	if e != nil {
		return "", project.ErrDependency
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(body, &fields) != nil || fields == nil {
		return "", project.ErrDependency
	}
	ref, exists := fields["content_ref"]
	if !exists {
		return "", project.ErrDependency
	}
	delete(fields, "content_ref")
	if input.ContentRef == nil {
		if !bytes.Equal(bytes.TrimSpace(ref), []byte("null")) {
			return "", project.ErrDependency
		}
	} else {
		var echoed project.ContentRef
		if strictjson.Decode(bytes.NewReader(ref), 16<<10, &echoed) != nil || echoed != *input.ContentRef {
			return "", project.ErrDependency
		}
	}
	var out struct {
		Allowed  bool                  `json:"allowed"`
		Action   string                `json:"action"`
		Target   ProjectTransferTarget `json:"target"`
		Revision string                `json:"authorization_revision"`
	}
	rest, _ := json.Marshal(fields)
	if strictjson.Decode(bytes.NewReader(rest), 16<<10, &out) != nil || !out.Allowed || out.Action != input.Action || out.Target != input.Target || !projectTransferSHA(out.Revision) {
		return "", project.ErrDependency
	}
	return out.Revision, nil
}
