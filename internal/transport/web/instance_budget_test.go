package web

import (
	"strings"
	"testing"
)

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

func TestInstanceBudgetWithdrawn(t *testing.T) {
	for _, name := range []string{"comfyui.budget", "blender.budget", "budget", "image.budget"} {
		if !instanceBudgetCall([]byte(`{"method":"tools/call","params":{"name":"` + name + `"}}`)) {
			t.Fatal(name)
		}
	}
	if instanceBudgetCall([]byte(`{"method":"tools/call","params":{"name":"scene.get"}}`)) {
		t.Fatal("business call blocked")
	}
	data, err := instanceDirectory([]byte(`{"method":"tools/list"}`), []byte(`{"id":1234567890123456789,"result":{"tools":[{"name":"comfyui.budget"},{"name":"scene.get"}],"nextCursor":"page2"}}`))
	if err != nil || strings.Contains(string(data), "budget") || !strings.Contains(string(data), "scene.get") || !strings.Contains(string(data), "page2") || !strings.Contains(string(data), "1234567890123456789") {
		t.Fatal(string(data), err)
	}
}
