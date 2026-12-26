package imageresult

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/application"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// Read checks a saved Image result using service credentials only. MCP callers
// always pass false, independent of the dashboard session's display settings.
func Read(ctx context.Context, client *http.Client, endpoint, token string, principal project.Principal, projectID, artifactID string, include bool) (application.ImageResultStatus, int, error) {
	var value application.ImageResultStatus
	u, err := url.Parse(endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || token == "" || !principal.Valid() {
		return value, 503, fmt.Errorf("image result service unavailable")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/internal/results/read"
	body, _ := json.Marshal(map[string]string{"project_id": projectID, "artifact_id": artifactID})
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u.String(), bytes.NewReader(body))
	if err != nil {
		return value, 503, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-User-Id", principal.SubjectID)
	req.Header.Set("X-Organization-Id", principal.OrganizationID)
	req.Header.Set("X-Request-Id", principal.RequestID)
	if include {
		req.Header.Set("X-VF-Include-NSFW", "1")
	}
	response, err := client.Do(req)
	if err != nil {
		return value, 503, err
	}
	defer response.Body.Close()
	if response.StatusCode != 200 {
		if response.StatusCode == 403 || response.StatusCode == 404 {
			return value, response.StatusCode, nil
		}
		return value, 503, fmt.Errorf("image result service unavailable")
	}
	data, err := strictjson.ReadValue(response.Body, 4096)
	if err != nil {
		return value, 503, err
	}
	var fields map[string]json.RawMessage
	var rating map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || len(fields) != 4 || len(fields["project_id"]) == 0 || len(fields["artifact_id"]) == 0 || len(fields["sha256"]) == 0 || json.Unmarshal(fields["content_rating"], &rating) != nil || len(rating) != 3 || len(rating["rating"]) == 0 || len(rating["source"]) == 0 || len(rating["human_cleared"]) == 0 || string(rating["human_cleared"]) == "null" || json.Unmarshal(data, &value) != nil {
		return value, 503, fmt.Errorf("invalid image result response")
	}
	return value, 200, nil
}
