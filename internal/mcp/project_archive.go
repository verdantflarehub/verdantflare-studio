package mcp

// A user-requested export is separate from a production handoff.
const generatedMediaInstructions = `Keep original VF-generated images and videos on the server. Pass fixed references between services and return Studio preview links by default. For production or recovery, do not download, relay or re-upload media via the client or ask the user to transfer it. If handoff fails, check the original job and resume server-side only; report missing capabilities. When the user explicitly requests a download or export, use existing authorized tools to deliver copies of only the requested files.`

const ProjectArchiveInstructions = generatedMediaInstructions + "\n" + `For AI short-drama creation or revision tasks, save each completed stage to the same Studio Project (category ai_short_drama), unless the user requests only a local text draft. Open the project first and preserve its real project_id across script, Image, Video, Music and Blender work. Archive script packages, settings, candidates, revisions, lighting/time/weather states, Blender projects, shots and deliverables as applicable. Preserve stable object IDs, state/version distinctions, change notes, generation records and fixed references in the project-content domain document. Use discovered Project/Artifact schemas and expected_revision_id. Only external inputs may need an upload. A native media artifact ID is not a central ContentRef. If a service already committed the output, read that revision instead of duplicating it. Verify every output through its global object, material kind, state, production version and fixed file_refs before reporting synchronization. Manifest-only uploads are archived files with material associations still pending. Keep character identity separate from linked wardrobe Looks; bind text layers to their actual prop carriers. Scope definition_refs to the individual object or state; do not attach multi-character review sheets to every character. For page delivery verify state/version navigation and return to the owning list. Verify the saved revision and content before reporting synchronization. Recover unknown writes with the original IDs and commit_status; never regenerate paid content merely because synchronization failed. Read-only discussion causes no writes. Saving candidates does not approve, select or publish them to World; World publication requires an explicitly chosen version and its source project/revision.`

const projectArchiveToolHint = "AI short-drama stage outputs must be saved and verified in the same Studio Project except local text drafts. Verify object/kind → state → version → file_refs associations, not just uploaded files. Keep fixed versions, states, change history and scoped source references; preserve candidate approval status. Follow the host initialization archive instructions."

func archiveGuidanceDomain(domain string) bool {
	switch domain {
	case "project", "artifact", "world", "image", "video", "music", "blender", "speech":
		return true
	default:
		return false
	}
}
