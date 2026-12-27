package mcp

import "sort"

// Legacy catalogs include the removed quote. Validate the full published
// directory before filtering it, so desktop policy hashes remain binding.
const blenderBudget = "blender.budget"

func blenderCatalogNames(size int) []string {
	names := append([]string(nil), desktopBlenderNames...)
	extra := size - len(names)
	if extra < 0 || extra > 3 {
		return nil
	}
	if extra >= 2 {
		names = append(names, "scene.export_camera_depth_priors", "scene.analyze_blindspots")
	}
	if extra == 1 || extra == 3 {
		names = append(names, blenderBudget)
	}
	sort.Strings(names)
	return names
}
