package web

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/verdantflarehub/verdantflare-studio/internal/mcp"
	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
	clientv3 "go.etcd.io/etcd/client/v3"
)

// A grant is an explicit delegation to read the final output of ONE personal
// submission. Only the authenticated owner can register it. No browser token,
// prompt, caller-selected artifact path or source input is retained.
type galleryGrant struct {
	Owner, Organization, Project, Medium, Key string
	Created                                   int64
	Task                                      string
	Outputs                                   []galleryOutput
}
type galleryOutput struct {
	Artifact, SHA256, Store, Version string
}
type galleryCard struct {
	ID      string `json:"id"`
	Index   int    `json:"index"`
	Created int64  `json:"created"`
}

var galleryMedia = map[string]*regexp.Regexp{
	"image":  regexp.MustCompile("^imgtask-[0-9a-f]{16}$"),
	"video":  regexp.MustCompile("^(video_task_[a-f0-9]{32}|vec-[0-9]{14}-[0-9]{4,})$"),
	"music":  regexp.MustCompile("^task_[0-9a-f]{12}$"),
	"speech": regexp.MustCompile("^[0-9a-f-]{36}$"),
}
var galleryDigest = regexp.MustCompile("^[0-9a-f]{64}$")
var galleryImage = regexp.MustCompile("^art-[0-9a-f]{16}$")
var galleryMediaID = regexp.MustCompile("^art_[0-9a-f]{32}$")
var notReady = errors.New("unverified creation output")

func (g galleryGrant) id() string {
	h := sha256.Sum256([]byte(g.Organization + "/" + g.Owner + "/" + g.Medium + "/" + g.Project + "/" + g.Key))
	return hex.EncodeToString(h[:])
}

type galleryCaller interface {
	CallVerified(context.Context, string, map[string]any, project.Principal, string) (any, int, error)
}

func galleryRead(ctx context.Context, gw galleryCaller, p project.Principal, tool, space string, args map[string]any) (map[string]any, error) {
	result, status, err := gw.CallVerified(mcp.WithProjectAuthority(ctx, p, false), tool, args, p, space)
	if err != nil || status != 200 {
		return nil, notReady
	}
	raw, err := json.Marshal(result)
	var row map[string]any
	if err != nil || json.Unmarshal(raw, &row) != nil || row == nil || row["isError"] == true {
		return nil, notReady
	}
	if nested, ok := row["structuredContent"].(map[string]any); ok {
		row = nested
	}
	if row["error"] != nil || row["isError"] == true {
		return nil, notReady
	}
	return row, nil
}

func gallerySpace(ctx context.Context, gw galleryCaller, p project.Principal, space string) bool {
	row, err := galleryRead(ctx, gw, p, "project.creation_space", "", map[string]any{"action": "lookup"})
	return err == nil && project.ValidID(space) && row["state"] == "ready" && row["project_id"] == space
}

// Read by the original business key, never a task ID supplied by a viewer.
// A stale receipt or nonterminal job grants access to nothing.
func (g galleryGrant) resolve(ctx context.Context, gw galleryCaller, p project.Principal) (galleryGrant, error) {
	if p.OrganizationID != g.Organization || p.SubjectID != g.Owner || !p.Valid() || galleryMedia[g.Medium] == nil || !gallerySpace(ctx, gw, p, g.Project) {
		return g, notReady
	}
	key := "idempotency_key"
	if g.Medium == "music" {
		key = "request_id"
	}
	status, err := galleryRead(ctx, gw, p, g.Medium+".status", g.Project, map[string]any{"project_id": g.Project, key: g.Key})
	task, _ := status["task_id"].(string)
	if err != nil || status["project_id"] != g.Project || !galleryMedia[g.Medium].MatchString(task) ||
		(g.Medium != "speech" && status[key] != g.Key) || (g.Medium == "video" && status["video_task_id"] != task) ||
		(g.Task != "" && g.Task != task) || (status["status"] != "completed" && status["status"] != "succeeded") {
		return g, notReady
	}
	args := map[string]any{"task_id": task}
	if g.Medium == "speech" {
		args["project_id"] = g.Project
	}
	result, err := galleryRead(ctx, gw, p, g.Medium+".result", g.Project, args)
	if err != nil || result["project_id"] != g.Project || result["task_id"] != task {
		return g, notReady
	}
	outputs, err := galleryOutputs(g.Medium, result)
	if err != nil {
		return g, err
	}
	if g.Task != "" {
		if len(g.Outputs) != len(outputs) {
			return g, notReady
		}
		for i := range outputs {
			if g.Outputs[i] != outputs[i] {
				return g, notReady
			}
		}
	}
	g.Task, g.Outputs = task, outputs
	return g, nil
}

func galleryOutputs(medium string, row map[string]any) ([]galleryOutput, error) {
	entries, _ := row["outputs"].([]any)
	switch medium {
	case "image":
		if row["received_count"] != float64(len(entries)) || (row["status"] != nil && row["status"] != "completed" && row["status"] != "succeeded") {
			return nil, notReady
		}
	case "video":
		if row["status"] != "succeeded" || row["video_task_id"] != row["task_id"] {
			return nil, notReady
		}
		media, _ := row["media"].(map[string]any)
		hash := row["output_sha256"]
		if hash == nil {
			hash = media["sha256"]
		}
		if media["sha256"] != nil && hash != media["sha256"] {
			return nil, notReady
		}
		entries = []any{map[string]any{"artifact_id": row["artifact_id"], "sha256": hash}}
	case "music":
		entries, _ = row["artifacts"].([]any)
		if row["operation"] != "music.generate" || row["status"] != "completed" || len(entries) != 1 {
			return nil, notReady
		}
	case "speech":
		if row["status"] != "succeeded" {
			return nil, notReady
		}
	default:
		return nil, notReady
	}
	seen := map[string]bool{}
	var out []galleryOutput
	for _, v := range entries {
		e, ok := v.(map[string]any)
		if !ok {
			return nil, notReady
		}
		if medium == "speech" && e["name"] != "original.wav" {
			continue
		}
		var o galleryOutput
		o.SHA256, _ = e["sha256"].(string)
		o.Artifact, _ = e["artifact_id"].(string)
		switch medium {
		case "speech":
			ref, _ := e["content_ref"].(map[string]any)
			o.Artifact, _ = ref["artifact_id"].(string)
			o.Store, _ = ref["store_id"].(string)
			o.Version, _ = ref["version_id"].(string)
			if !project.ValidID(o.Artifact) || !project.ValidID(o.Store) || !project.ValidID(o.Version) {
				return nil, notReady
			}
		case "image":
			if !galleryImage.MatchString(o.Artifact) {
				return nil, notReady
			}
		default:
			if !galleryMediaID.MatchString(o.Artifact) {
				return nil, notReady
			}
		}
		if !galleryDigest.MatchString(o.SHA256) || seen[o.Artifact] {
			return nil, notReady
		}
		seen[o.Artifact] = true
		out = append(out, o)
	}
	if len(out) == 0 || len(out) > 16 || (medium == "speech" && len(out) != 1) || (medium == "image" && (out[0].Artifact != row["artifact_id"] || out[0].SHA256 != row["sha256"])) {
		return nil, notReady
	}
	return out, nil
}

func validGalleryKey(medium, key string) bool {
	switch medium {
	case "music":
		return project.ValidID(key)
	case "speech":
		return len(key) == 43 && key[:7] == "speech:" && project.ValidID(key[7:])
	default:
		return len(key) == 101 && project.ValidID(key[:36]) && key[36] == ':' && galleryDigest.MatchString(key[37:])
	}
}

func (s *Server) gallery(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Cross-Origin-Resource-Policy", "same-origin")
	medium := c.Param("medium")
	if galleryMedia[medium] == nil || c.GetHeader("Authorization") != "" || c.Request.URL.RawQuery != "" {
		c.Status(404)
		return
	}
	viewer, ok := s.authenticateMCP(c)
	if !ok {
		return
	}
	s.mu.Lock()
	db, gw := s.etcd, s.mcpGateway
	s.mu.Unlock()
	if db == nil || gw == nil {
		c.Status(503)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 25*time.Second)
	defer cancel()
	prefix := "/verdantflare/studio/creation-grants/v1/" + viewer.OrganizationID + "/" + medium + "/"
	if c.Request.Method == "POST" {
		var in struct {
			Project string `json:"project"`
			Key     string `json:"key"`
		}
		if c.GetHeader("Origin") != s.origin || c.GetHeader("X-User-Id") != viewer.SubjectID || c.GetHeader("X-Organization-Id") != viewer.OrganizationID ||
			strictjson.Decode(c.Request.Body, 1024, &in) != nil || !validGalleryKey(medium, in.Key) || !gallerySpace(ctx, gw, viewer, in.Project) {
			c.Status(403)
			return
		}
		g := galleryGrant{Organization: viewer.OrganizationID, Owner: viewer.SubjectID, Project: in.Project, Medium: medium, Key: in.Key, Created: time.Now().UnixMilli()}
		key := prefix + g.id()
		raw, _ := json.Marshal(g)
		_, err := db.Txn(ctx).If(clientv3.Compare(clientv3.Version(key), "=", 0)).Then(clientv3.OpPut(key, string(raw))).Commit()
		if err != nil {
			c.Status(503)
			return
		}
		c.Status(204)
		return
	}
	id := c.Param("id")
	opts := []clientv3.OpOption{clientv3.WithPrefix(), clientv3.WithSort(clientv3.SortByCreateRevision, clientv3.SortDescend), clientv3.WithLimit(48)}
	if id != "" {
		if !galleryDigest.MatchString(id) {
			c.Status(404)
			return
		}
		opts = nil
	}
	records, err := db.Get(ctx, prefix+id, opts...)
	if err != nil {
		c.Status(503)
		return
	}
	cards := []galleryCard{}
	pending := false
	for _, v := range records.Kvs {
		var g galleryGrant
		if json.Unmarshal(v.Value, &g) != nil || g.Organization != viewer.OrganizationID || g.Medium != medium || prefix+g.id() != string(v.Key) || !validGalleryKey(medium, g.Key) {
			continue
		}
		// The saved grant selects the owner and immutable submission. An org
		// viewer can only select a public card, never a project, tool or asset.
		owner := project.Principal{SubjectID: g.Owner, OrganizationID: g.Organization, RequestID: viewer.RequestID}
		if id != "" || g.Task == "" {
			bound, err := g.resolve(ctx, gw, owner)
			if err != nil {
				pending = pending || viewer.SubjectID == g.Owner
				continue
			}
			if g.Task == "" {
				data, _ := json.Marshal(bound)
				key := string(v.Key)
				res, err := db.Txn(ctx).If(clientv3.Compare(clientv3.ModRevision(key), "=", v.ModRevision)).Then(clientv3.OpPut(key, string(data))).Commit()
				if err != nil || !res.Succeeded {
					pending = true
					continue
				}
				g = bound
			}
		}
		if id != "" {
			index, e := strconv.Atoi(c.Param("index"))
			if e != nil || index < 0 || index >= len(g.Outputs) {
				c.Status(404)
				return
			}
			s.galleryContent(c, gw, owner, medium, g.Outputs[index])
			return
		}
		for i := range g.Outputs {
			cards = append(cards, galleryCard{ID: g.id(), Index: i, Created: g.Created})
		}
	}
	if id != "" {
		c.Status(404)
		return
	}
	c.JSON(200, gin.H{"items": cards, "pending": pending})
}

// Buffer within a bounded size and verify the original digest before returning
// any bytes. Upstream JSON, response headers and redirects never go to viewers.
func (s *Server) galleryContent(c *gin.Context, gw *mcp.Gateway, p project.Principal, medium string, o galleryOutput) {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()
	headers := map[string]string{"X-Request-Id": p.RequestID, "X-User-Id": p.SubjectID, "X-Organization-Id": p.OrganizationID}
	path := "/artifacts/" + o.Artifact + "/content"
	var response *http.Response
	var err error
	switch medium {
	case "image":
		s.mu.Lock()
		cfg := s.imageConfig
		s.mu.Unlock()
		req, e := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(cfg.URL, "/")+path, nil)
		if e != nil || cfg.Token == "" || !imageContent.MatchString(path) {
			c.Status(503)
			return
		}
		req.Header.Set("Authorization", "Bearer "+cfg.Token)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		response, err = s.proxyClient().Do(req)
	case "video":
		response, _, err = gw.VideoContent(ctx, path, "", headers)
	case "music":
		response, _, err = gw.MusicContent(ctx, "/mcp-content/music"+path, "", headers)
	case "speech":
		response, _, err = gw.Transfer(ctx, p, "GET", "/v2/artifacts/"+o.Version+"/content", "store_id="+o.Store+"&artifact_id="+o.Artifact, nil, 0)
	}
	if err != nil || response == nil {
		c.Status(404)
		return
	}
	defer response.Body.Close()
	if response.StatusCode != 200 || response.ContentLength <= 0 || response.ContentLength > 512<<20 {
		c.Status(404)
		return
	}
	file, err := os.CreateTemp("", "studio-preview-*")
	if err != nil {
		c.Status(503)
		return
	}
	defer os.Remove(file.Name())
	defer file.Close()
	h := sha256.New()
	n, err := io.CopyN(io.MultiWriter(file, h), response.Body, response.ContentLength)
	if err != nil || n != response.ContentLength || hex.EncodeToString(h.Sum(nil)) != o.SHA256 {
		c.Status(502)
		return
	}
	var data [512]byte
	count, err := file.ReadAt(data[:], 0)
	if err != nil && err != io.EOF {
		c.Status(502)
		return
	}
	typ := http.DetectContentType(data[:count])
	if !(medium == "image" && (typ == "image/png" || typ == "image/jpeg" || typ == "image/webp") || medium == "video" && typ == "video/mp4" || (medium == "music" || medium == "speech") && typ == "audio/wave") {
		c.Status(415)
		return
	}
	c.Header("Content-Type", typ)
	http.ServeContent(c.Writer, c.Request, "", time.Time{}, io.NewSectionReader(file, 0, n))
}
