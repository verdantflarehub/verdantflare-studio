package mcp

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"strings"
	"time"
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

func validMusicArguments(name string, args map[string]any) bool {
	if !musicTool(name) {
		return true
	}
	if name == "music.audio.bind" {
		id, _ := args["artifact_id"].(string)
		if !validMediaID(id) {
			return false
		}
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
