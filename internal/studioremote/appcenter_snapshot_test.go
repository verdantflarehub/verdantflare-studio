package studioremote

import "testing"

func TestAppSnapshotPathAllowlist(t *testing.T) {
	if !Allowed("GET", "/studio/appcenter/v1/apps/chatgpt/snapshot") {
		t.Fatalf("expected GET snapshot path to be allowed")
	}
	if !Allowed("GET", "/studio/appcenter/v1/apps/image-mcp/snapshot") {
		t.Fatalf("expected GET image-mcp snapshot path to be allowed")
	}
	for _, tc := range []struct{ method, path string }{
		{"POST", "/studio/appcenter/v1/apps/chatgpt/snapshot"},
		{"GET", "/studio/appcenter/v1/apps/chatgpt/snapshot?ns=kube-system"},
		{"GET", "/studio/appcenter/v1/apps/../view/snapshot"},
		{"GET", "/studio/appcenter/v1/apps/BAD_ID/snapshot"},
		{"GET", "/studio/appcenter/v1/apps/chatgpt/snapshot/extra"},
	} {
		if Allowed(tc.method, tc.path) {
			t.Fatalf("expected %s %s to be denied", tc.method, tc.path)
		}
	}
}
