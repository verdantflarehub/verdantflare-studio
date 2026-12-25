package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const MusicGenerateTimeout = 65 * time.Minute
const musicContentPrefix = "/mcp-content/music"

func MusicContentPath(path string) bool {
	return strings.HasPrefix(path, musicContentPrefix+"/") && VideoContentPath(strings.TrimPrefix(path, musicContentPrefix))
}

func musicTool(name string) bool {
	switch musicOperation(name) {
	case "music.generate", "music.redraw", "duet.plan", "duet.instrumental", "duet.vocal", "duet.preview", "stems.separate", "voice.prepare", "voice.train", "voice.convert", "lyrics.align", "mix.master", "asset.import", "music.audio.bind":
		return true
	}
	return false
}

// Only non-media reports may keep legacy links. Audio is served by Artifact.
func musicReport(m string) bool {
	mt, _, err := mime.ParseMediaType(m)
	return err == nil && (mt == "application/json" || mt == "text/plain" || mt == "application/lrc")
}

func musicResult(raw json.RawMessage) json.RawMessage {
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&value) != nil {
		return raw
	}
	var visit func(any)
	visit = func(v any) {
		switch node := v.(type) {
		case []any:
			for _, child := range node {
				visit(child)
			}
		case map[string]any:
			mt, _ := node["media_type"].(string)
			if mt == "" {
				mt, _ = node["mimeType"].(string)
			}
			if !musicReport(mt) {
				for _, key := range []string{"download_path", "download_url", "uri", "data_url", "audio_wav_base64", "data_b64", "content_path", "base64"} {
					delete(node, key)
				}
				if id, _ := node["artifact_id"].(string); strings.HasPrefix(id, "art_") {
					delete(node, "artifact_id")
				}
			}
			if blocks, ok := node["content"].([]any); ok {
				filtered := blocks[:0]
				for _, b := range blocks {
					item, _ := b.(map[string]any)
					typ, _ := item["type"].(string)
					kind, _ := item["mimeType"].(string)
					if typ == "text" || typ == "resource_link" && musicReport(kind) {
						filtered = append(filtered, b)
					}
				}
				node["content"] = filtered
			}
			for key, child := range node {
				if text, ok := child.(string); ok {
					switch key {
					case "download_path", "download_url", "uri":
						u, err := url.Parse(text)
						if err == nil && u.RawPath == "" && u.RawQuery == "" && u.Fragment == "" && u.User == nil && VideoContentPath(u.Path) {
							u.Path = musicContentPrefix + u.Path
							node[key] = u.String()
						}
					case "text":
						if json.Valid([]byte(text)) {
							node[key] = string(musicResult(json.RawMessage(text)))
						}
					}
				} else {
					visit(child)
				}
			}
		}
	}
	visit(value)
	encoded, err := json.Marshal(value)
	if err != nil {
		return raw
	}
	return encoded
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
