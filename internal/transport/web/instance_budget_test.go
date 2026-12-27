package web

import "testing"

func TestInstanceBudgetReply(t *testing.T) {
	for _, name := range []string{"blender.budget", "comfyui.budget", "comfyui.run"} {
		body := []byte(`{"method":"tools/call","params":{"name":"` + name + `","arguments":{"tool":"instance.read"}}}`)
		if !validInstanceReply(body, []byte(`{"result":{"structuredContent":{"tool":"instance.read","basis":{"count":1},"points":null,"estimated_at":"2026-12-27T00:00:00Z","status":"free","items":[],"reason":null}}}`)) {
			t.Error(name)
		}
		if validInstanceReply(body, []byte(`{"result":{"structuredContent":{"basis":{"inputs":[{"token":"x"}]}}}}`)) != (name == "comfyui.run") {
			t.Error(name)
		}
	}
}
