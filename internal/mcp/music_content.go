package mcp

import (
	"context"
	"errors"
	"maps"
	"mime"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
)

const MusicGenerateTimeout = 65 * time.Minute
const musicContentPrefix = "/mcp-content/music"

func MusicContentPath(path string) bool {
	return strings.HasPrefix(path, musicContentPrefix+"/") && VideoContentPath(strings.TrimPrefix(path, musicContentPrefix))
}

// Blender instance tools use their own alias-qualified directory.
func legacyMusicImport(name string) bool {
	return name == "asset.import" || name == "music.asset.import"
}

func musicTool(name string) bool {
	domain, _, _ := strings.Cut(name, ".")
	switch domain {
	case "music", "music3", "acestep", "uvr5", "rvc", "yue2":
		return true
	}
	return !strings.HasPrefix(name, "speech.") && audioToolAllowed(name)
}

// Check alternate schema branches too, even if the caller omits the flag.
func musicSchemaSafe(node any, depth int) bool {
	if depth > 64 {
		return false
	}
	switch v := node.(type) {
	case map[string]any:
		props, _ := v["properties"].(map[string]any)
		for field, spec := range props {
			key := strings.ToLower(field)
			if transportField(key) {
				return false
			}
			single, many := mediaIDFields(key, true)
			if single && !operatorArtifactSchema(spec) {
				return false
			}
			if many {
				array, _ := spec.(map[string]any)
				if array["type"] != "array" || !operatorArtifactSchema(array["items"]) {
					return false
				}
			}
		}
		for _, child := range v {
			if !musicSchemaSafe(child, depth+1) {
				return false
			}
		}
	case []any:
		for _, child := range v {
			if !musicSchemaSafe(child, depth+1) {
				return false
			}
		}
	}
	return true
}

func fixedMusicDefinition(tool ToolDefinition) bool {
	switch tool.Name {
	case "music3.generate", "acestep.generate", "uvr5.separate", "rvc.convert", "yue2.generate":
		return musicSchemaSafe(tool.InputSchema, 0)
	}
	// Older registrations returned a native track even for a fixed WAV input.
	if tool.Name != "music.audio.bind" {
		return true
	}
	fields, _ := tool.InputSchema["properties"].(map[string]any)
	if tool.InputSchema["type"] != "object" || len(fields) != 5 ||
		!schemaStringSet(tool.InputSchema["required"], "project_id", "filename", "expected_sha256", "source", "artifact_id") {
		return false
	}
	for _, key := range []string{"project_id", "filename", "expected_sha256"} {
		field, _ := fields[key].(map[string]any)
		if field["type"] != "string" {
			return false
		}
	}
	source, _ := fields["source"].(map[string]any)
	return source["type"] == "object" && operatorArtifactSchema(fields["artifact_id"]) && musicSchemaSafe(source, 0)
}

// Music's project_audio accepts service identifiers as well as UUIDs.
var musicSourceID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)

func validMusicSource(source map[string]any) bool {
	valid := func(key string) bool {
		id, _ := source[key].(string)
		return musicSourceID.MatchString(strings.TrimSpace(id))
	}
	switch source["kind"] {
	case "project_file":
		return valid("revision_id") && (len(source) == 2 || len(source) == 3 && valid("file_id"))
	case "speech_output":
		return len(source) == 3 && valid("task_id") && musicWAVLabel(source["output_name"])
	}
	return false
}

func musicWAVLabel(value any) bool {
	filename, ok := value.(string)
	return ok && utf8.ValidString(filename) && utf8.RuneCountInString(filename) <= 128 &&
		len(filename) > 4 && strings.EqualFold(filename[len(filename)-4:], ".wav") &&
		strings.TrimSpace(filename) == filename && !strings.ContainsAny(filename, "/\\:") &&
		strings.IndexFunc(filename, unicode.IsControl) < 0
}

func validMusicArguments(name string, args map[string]any) bool {
	if !musicTool(name) {
		return true
	}
	if name == "music.budget" && args["tool"] == "music.audio.bind" {
		inner, ok := args["arguments"].(map[string]any)
		return ok && len(args) == 2 && validMusicArguments("music.audio.bind", inner)
	}
	if name == "music.audio.bind" {
		id, _ := args["artifact_id"].(string)
		pid, _ := args["project_id"].(string)
		digest, _ := args["expected_sha256"].(string)
		source, _ := args["source"].(map[string]any)
		if len(args) != 5 || !project.ValidID(pid) || !validMediaID(id) || !musicWAVLabel(args["filename"]) ||
			!projectTransferSHA(strings.ToLower(strings.TrimSpace(digest))) || !validMusicSource(source) {
			return false
		}
		// The binding schema requires a WAV basename. Only exempt this exact
		// top-level label from the transport filter, never a nested filename.
		args = maps.Clone(args)
		delete(args, "filename")
	}
	return validBusinessMedia(args, "music")
}

// Only non-media reports may keep legacy links. Audio is served by Artifact.
func musicReport(m string) bool {
	mt, _, err := mime.ParseMediaType(m)
	return err == nil && (mt == "application/json" || mt == "text/plain" || mt == "application/lrc")
}

func (g *Gateway) MusicContent(ctx context.Context, path, byteRange string, identity map[string]string) (*http.Response, int, error) {
	if !MusicContentPath(path) {
		return nil, 400, errors.New("invalid music content path")
	}
	r, status, err := g.legacyMediaContent(ctx, "music", "music.generate", strings.TrimPrefix(path, musicContentPrefix), byteRange, identity)
	if err == nil && (status == 200 || status == 206) && !musicReport(r.Header.Get("Content-Type")) {
		r.Body.Close()
		return nil, 404, errors.New("audio requires a fixed Artifact version")
	}
	return r, status, err
}
