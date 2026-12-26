package mcp

import (
	"context"
	"errors"
	"maps"
	"mime"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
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

// An old Music3 operator can return inline WAV data. Reject its registration
// even when the caller omits the flag, including alternate schema branches.
func music3SchemaSafe(node any, depth int) bool {
	if depth > 64 {
		return false
	}
	switch v := node.(type) {
	case map[string]any:
		props, _ := v["properties"].(map[string]any)
		for field := range props {
			if transportField(strings.ToLower(field)) {
				return false
			}
		}
		for _, child := range v {
			if !music3SchemaSafe(child, depth+1) {
				return false
			}
		}
	case []any:
		for _, child := range v {
			if !music3SchemaSafe(child, depth+1) {
				return false
			}
		}
	}
	return true
}

func fixedMusicDefinition(tool ToolDefinition) bool {
	if tool.Name == "music3.generate" {
		return music3SchemaSafe(tool.InputSchema, 0)
	}
	// Older registrations returned a native track even for a fixed WAV input.
	if tool.Name != "music.audio.bind" {
		return true
	}
	fields, _ := tool.InputSchema["properties"].(map[string]any)
	return operatorArtifactSchema(fields["artifact_id"])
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
		if !validMediaID(id) || !musicWAVLabel(args["filename"]) {
			return false
		}
		if source, ok := args["source"].(map[string]any); ok && source["kind"] == "speech_output" && !musicWAVLabel(source["output_name"]) {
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
