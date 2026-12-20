package mcp

import (
	"log/slog"
	"sort"
)

// Only these operations changed public names. In particular asset.import
// prepares audio on legacy servers and must never reach a World handler.
var musicRenames = map[string]string{
	"duet.instrumental":  "music.duet.instrumental",
	"duet.plan":          "music.duet.plan",
	"duet.preview":       "music.duet.preview",
	"duet.vocal":         "music.duet.vocal",
	"lyrics.align":       "music.lyrics.align",
	"mix.master":         "music.mix.master",
	"mix.render":         "music.mix.render",
	"stems.separate":     "music.stems.separate",
	"voice.convert":      "music.voice.convert",
	"voice.prepare":      "music.voice.prepare",
	"voice.process":      "music.voice.process",
	"voice.train":        "music.voice.train",
	"voice.tune":         "music.voice.tune",
	"workflow.preflight": "music.workflow.preflight",
}

func musicOperation(name string) string {
	for old, current := range musicRenames {
		if name == current {
			return old
		}
	}
	return name
}

// ResolveMusicName uses only the caller's authorized directory. Never switch
// routes after a call, including when its outcome is unknown.
func ResolveMusicName(name string, tools []ToolDefinition) string {
	old := musicOperation(name)
	current, renamed := musicRenames[old]
	if !renamed {
		return name
	}
	found := ""
	for _, t := range tools {
		if t.Name == current || t.Name == old {
			if found != "" {
				return ""
			}
			found = t.Name
		}
	}
	if found != "" && found != name {
		auditMusicAlias(name, found)
	}
	return found
}

func (d *DesktopAudio) registeredName(name string) string {
	old := musicOperation(name)
	if current, ok := musicRenames[old]; ok {
		if _, found := d.definitions[current]; found {
			return current
		}
		if _, found := d.definitions[old]; found {
			return old
		}
	}
	return name
}

// Keep the approved desktop subset. New score tools still require a
// separate policy, even if the service advertises them.
func currentDesktopMusicNames() []string {
	names := make([]string, 0, len(desktopMusicNames)-1)
	for _, name := range desktopMusicNames {
		if name == "asset.import" {
			continue
		}
		if public, ok := musicRenames[name]; ok {
			name = public
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func IsMusicRename(name string) bool {
	_, ok := musicRenames[musicOperation(name)]
	return ok
}

func auditMusicAlias(requested, registered string) {
	if public, ok := musicRenames[musicOperation(requested)]; ok && requested != registered {
		slog.Info("music_alias", "requested", requested, "canonical", public, "registered", registered)
	}
}
