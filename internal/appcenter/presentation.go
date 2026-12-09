package appcenter

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

type AppOrdering struct {
	PriorityClass string `json:"priorityClass"`
	Order         *int   `json:"order,omitempty"`
}

type PresentationRecord struct {
	AppID        string       `json:"appId"`
	AppVersion   *string      `json:"appVersion"`
	Display      Display      `json:"display"`
	Ordering     *AppOrdering `json:"ordering,omitempty"`
	SourceRef    string       `json:"sourceRef"`
	SourceDigest string       `json:"sourceDigest"`
}
type PresentationRegistry struct {
	SchemaVersion int                  `json:"schemaVersion"`
	Revision      string               `json:"revision"`
	Groups        []Group              `json:"groups"`
	Records       []PresentationRecord `json:"records"`
}

// retiredPresentationKeys lists v1 fields that historical mounted registries
// still carry. They are stripped before strict validation and never re-emitted.
var retiredPresentationKeys = []string{"quality", "origin"}

// stripRetiredPresentationKeys keeps previously published ConfigMaps readable
// after the schema dropped retired fields. Any other unknown key still fails.
func stripRetiredPresentationKeys(r io.Reader) (io.Reader, error) {
	raw, err := io.ReadAll(io.LimitReader(r, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, ErrInvalid
	}
	// Strict parsing first, so stripping never masks duplicate keys.
	if _, err := strictjson.ReadValue(bytes.NewReader(raw), 1<<20); err != nil {
		return nil, ErrInvalid
	}
	var doc map[string]json.RawMessage
	if json.Unmarshal(raw, &doc) != nil {
		return bytes.NewReader(raw), nil
	}
	var records []map[string]json.RawMessage
	if doc["records"] == nil || json.Unmarshal(doc["records"], &records) != nil {
		return bytes.NewReader(raw), nil
	}
	changed := false
	for _, record := range records {
		for _, key := range retiredPresentationKeys {
			if _, ok := record[key]; ok {
				delete(record, key)
				changed = true
			}
		}
		var display map[string]json.RawMessage
		if record["display"] == nil || json.Unmarshal(record["display"], &display) != nil || display == nil {
			continue
		}
		touched := false
		for _, key := range retiredPresentationKeys {
			if _, ok := display[key]; ok {
				delete(display, key)
				touched = true
			}
		}
		if touched {
			record["display"], _ = json.Marshal(display)
			changed = true
		}
	}
	if !changed {
		return bytes.NewReader(raw), nil
	}
	doc["records"], _ = json.Marshal(records)
	out, err := json.Marshal(doc)
	if err != nil {
		return nil, ErrInvalid
	}
	return bytes.NewReader(out), nil
}

func ReadPresentation(r io.Reader) (PresentationRegistry, error) {
	var reg PresentationRegistry
	cleaned, err := stripRetiredPresentationKeys(r)
	if err != nil {
		return reg, ErrInvalid
	}
	if Decode(cleaned, "presentation", 1<<20, &reg) != nil {
		return reg, ErrInvalid
	}
	groups := map[string]bool{}
	for _, g := range reg.Groups {
		if groups[g.ID] {
			return reg, ErrInvalid
		}
		groups[g.ID] = true
	}
	records := map[string]bool{}
	for _, record := range reg.Records {
		version := "*"
		if record.AppVersion != nil {
			version = *record.AppVersion
		}
		key := record.AppID + "@" + version
		if records[key] || !groups[record.Display.GroupID] || !fs.ValidPath(record.SourceRef) || strings.ContainsAny(record.SourceRef, "\\:") || record.SourceRef == "." {
			return reg, ErrInvalid
		}
		records[key] = true
	}
	return reg, nil
}

// Presentation metadata never creates an entry or permission. Missing optional
// registration is visible partial data; a configured malformed file is an error.
func LoadPresentation(ctx context.Context, path string, facts Facts) ([]Group, map[string]Metadata, Source, error) {
	source := Source{Source: "presentation", ReasonCode: Text("PRESENTATION_UNREGISTERED")}
	metadata := map[string]Metadata{}
	if err := ctx.Err(); err != nil {
		return nil, nil, source, err
	}
	if path == "" {
		return []Group{}, metadata, source, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, source, ErrUnavailable
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > 1<<20 {
		return nil, nil, source, ErrInvalid
	}
	raw, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, nil, source, ErrInvalid
	}
	reg, err := ReadPresentation(bytes.NewReader(raw))
	if err != nil {
		return nil, nil, source, err
	}
	records := map[string]Display{}
	ordering := map[string]*AppOrdering{}
	for _, r := range reg.Records {
		version := "*"
		if r.AppVersion != nil {
			version = *r.AppVersion
		} else {
			ordering[r.AppID] = r.Ordering
		}
		records[r.AppID+"@"+version] = r.Display
	}
	groupExists := map[string]bool{}
	for _, g := range reg.Groups {
		groupExists[g.ID] = true
	}
	standardGroups := map[string]Group{
		"image":   {ID: "image", Label: "图像", Order: 10},
		"music":   {ID: "music", Label: "音乐", Order: 20},
		"video":   {ID: "video", Label: "视频", Order: 30},
		"channel": {ID: "channel", Label: "渠道管理", Order: 35},
		"desktop": {ID: "desktop", Label: "桌面与3D", Order: 40},
		"system":  {ID: "system", Label: "系统", Order: 50},
	}
	for _, fact := range facts.Items {
		catDisp, candidate, _, sortOrder, hasMarketMeta := catalogDetails(fact)
		if hasMarketMeta && !groupExists[catDisp.GroupID] {
			if std, ok := standardGroups[catDisp.GroupID]; ok {
				reg.Groups = append(reg.Groups, std)
				groupExists[catDisp.GroupID] = true
			}
		}
		version := ""
		if candidate != nil {
			version = *candidate
		}
		if fact.Installation != nil {
			version = fact.Installation.AppVersion
		}
		display, ok := records[fact.AppID+"@"+version]
		if !ok {
			display, ok = records[fact.AppID+"@*"]
		}
		ord := ordering[fact.AppID]
		if hasMarketMeta && sortOrder != nil {
			ordVal := *sortOrder
			ord = &AppOrdering{PriorityClass: "standard", Order: &ordVal}
		}
		if ok {
			copy := display
			metadata[fact.CardKey] = Metadata{Display: &copy, Ordering: ord}
		} else if hasMarketMeta {
			copy := catDisp
			metadata[fact.CardKey] = Metadata{Display: &copy, Ordering: ord}
		}
	}
	now := time.Now().UTC()
	source = Source{Source: "presentation", Revision: Text(Digest(reg)), ObservedAt: &now}
	return reg.Groups, metadata, source, nil
}
