package web

import "testing"

func TestInstanceBudgetReply(t *testing.T) {
	for _, name := range []string{"blender.budget", "comfyui.budget", "comfyui.run"} {
		body := []byte(`{"method":"tools/call","params":{"name":"` + name + `"}}`)
		if !validInstanceReply(body, []byte(`{"result":{"structuredContent":{"basis":{"count":1}}}}`)) {
			t.Error(name)
		}
		if validInstanceReply(body, []byte(`{"result":{"structuredContent":{"basis":{"inputs":[{"token":"x"}]}}}}`)) != (name == "comfyui.run") {
			t.Error(name)
		}
	}
}
