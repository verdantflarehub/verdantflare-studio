package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"github.com/verdantflarehub/verdantflare-studio/internal/project"
	"github.com/verdantflarehub/verdantflare-studio/internal/strictjson"
)

// A projection of one permitted read, never a Project operation or approval.
const DirectorTake = "director_take"

const directorHandoff = "导演定意图、派岗和审镜。单镜与服务适配、预检、投送和查原号，偏离已审要求先报代价。回片查“导演收片”。"
const takeWorkflow = `只处理已有导演委托。单镜按原号查受理和固定输出，不重投。自然镜回读 project.production_read；短剧从 project.open 取当前修订的 project-content 引用。用 studio.invoke_tool，name=artifact.read、外层 director_take=原视频任务号，arguments 只含 mode=text、content_ref、access={project_id,project_revision_id}。仅返回该任务的交接提示。核对镜号和当版，旧版或不明先回查。
任务关联不等于候选。项目服务核对原任务、候选文件和固定视频，确实缺挂只补挂再回读，不改选用。技术岗核解码、时长、帧率、音轨和同步，缺项退原岗。导演原速连看当版声画和前后接点，记版本、时段、刺激与反应，按叙事和表演决定授权内选用或带时点返修。无实播证据待审，报告不能代签。`

func takeReadAvailable(tools []ToolDefinition) bool {
	var open, read bool
	for _, t := range tools {
		switch t.Name {
		case "project.open":
			open = true
		case "artifact.read":
			read = true
		}
	}
	return open && read
}

func takeReadScope(task string, args map[string]any) (project.Access, project.ContentRef, bool) {
	var access project.Access
	var ref project.ContentRef
	ok := videoTaskID.MatchString(task) && len(args) == 3 && args["mode"] == "text" &&
		decodeReadScope(args["access"], &access) == nil && project.ValidID(access.ProjectID) && project.ValidID(access.RevisionID) &&
		access == (project.Access{ProjectID: access.ProjectID, RevisionID: access.RevisionID}) &&
		decodeReadScope(args["content_ref"], &ref) == nil && ref.Valid()
	return access, ref, ok
}

// Only run after Gateway has authorized the exact revision and file. A file
// can be historical. It cannot establish the current head, playable media,
// a successful screening or permission to change anything.
func DirectorTakeReply(task string, args map[string]any, result any) any {
	fail := map[string]any{"isError": true, "content": []any{map[string]any{"type": "text", "text": "本次读文无法唯一核对任务和镜号。回查原项目、修订与来源，不重拍、不选用。"}}}
	access, ref, ok := takeReadScope(task, args)
	reply := liteReply(result, true)
	data, _ := reply["structuredContent"].(map[string]any)
	version, _ := data["version"].(map[string]any)
	body := textOf(data, "text")
	if !ok || reply["isError"] == true || data["mode"] != "text" || data["error"] != nil || body == "" || len(body) > project.MaxManifestBytes ||
		version["store_id"] != ref.StoreID || version["artifact_id"] != ref.ArtifactID || version["version_id"] != ref.VersionID {
		return fail
	}
	hash := sha256.Sum256([]byte(body))
	if version["sha256"] != hex.EncodeToString(hash[:]) {
		return fail
	}
	row := takeInDocument(body, task)
	if row == nil {
		return fail
	}
	row["project_id"] = access.ProjectID
	row["revision"] = access.RevisionID
	row["document_version"] = ref.VersionID
	row["task_id"] = task
	row["scope"] = "document_only"
	row["review"] = "pending_playback"
	out := map[string]any{}
	if !setLiteContent(out, map[string]any{"director_handoff": row}) {
		return fail
	}
	return out
}

// A short-drama document may contain other shoots, storyboards, keyframes,
// selected versions and untrusted prose. Never copy any of those into advice.
func takeInDocument(body, task string) map[string]any {
	raw, err := strictjson.ReadValue(strings.NewReader(body), project.MaxManifestBytes)
	var doc map[string]any
	if err != nil || json.Unmarshal(raw, &doc) != nil || doc["kind"] != "project-content" || doc["schema_version"] != float64(1) || doc["category"] != "ai_short_drama" {
		return nil
	}
	drama, _ := doc["ai_short_drama"].(map[string]any)
	episodes, _ := drama["episodes"].([]any)
	var found map[string]any
	for _, ep := range episodes {
		episode, _ := ep.(map[string]any)
		scenes, _ := episode["scenes"].([]any)
		for _, sc := range scenes {
			scene, _ := sc.(map[string]any)
			shots, _ := scene["shots"].([]any)
			for _, sh := range shots {
				shot, _ := sh.(map[string]any)
				run, _ := shot["run_ref"].(map[string]any)
				if run["service_id"] != "video" || run["run_id"] != task {
					continue
				}
				if found != nil {
					return nil
				}
				found = map[string]any{"episode_key": episode["key"], "scene_key": scene["key"], "shot_key": shot["key"]}
				for k := range found {
					if !videoTaskID.MatchString(textOf(found, k)) {
						return nil
					}
				}
				found["action"] = "verify_candidate"
				found["next"] = "项目岗核对本镜候选、原任务和固定视频，已有选用保持不动。核实后交技术岗，等待导演实播。"
				if onlyRunLinked(shot) {
					found["action"] = "check_binding"
					found["next"] = "只见任务关联。项目岗核实当前修订及原片成功、同源后只补挂并回读。缺能力报告原号，不重拍、不选用。"
				}
			}
		}
	}
	return found
}

func onlyRunLinked(shot map[string]any) bool {
	if _, ok := shot["selected_result_file_id"]; ok {
		return false
	}
	for _, key := range []string{"versions", "result_file_ids", "selected_versions"} {
		value, present := shot[key]
		if !present {
			continue
		}
		items, ok := value.([]any)
		if !ok || key == "result_file_ids" && len(items) > 0 {
			return false
		}
		for _, raw := range items {
			item, _ := raw.(map[string]any)
			if purpose := textOf(item, "purpose"); purpose != "keyframe" && purpose != "storyboard" {
				return false
			}
		}
	}
	return true
}
