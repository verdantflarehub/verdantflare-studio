package studioremote

import "testing"

func TestLegacySRRoutesAndThumbnailBinary(t *testing.T) {
	cases := []struct {
		adapter, method, target, wantKind string
		wantErr                           bool
	}{
		{"image-iframe-v1", "GET", "/sr?embed=1&theme=light&view=1", "text/html", false},
		{"image-iframe-v1", "GET", "/sr/new?embed=1", "text/html", false},
		{"image-iframe-v1", "GET", "/sr/tasks/imgtask-123?embed=1", "text/html", false},
		{"image-iframe-v1", "GET", "/sr/static/sr.js", "text/javascript", false},
		{"image-iframe-v1", "GET", "/sr/static/sr.css", "text/css", false},
		{"image-iframe-v1", "GET", "/api/sr/status", "application/json", false},
		{"image-iframe-v1", "GET", "/api/sr/tasks?q=foo&scale=2&project_id=default&status=completed&limit=20&before_cursor=abc", "application/json", false},
		{"image-iframe-v1", "GET", "/api/sr/tasks?unknown=1", "", true},
		{"image-iframe-v1", "GET", "/api/sr/tasks/imgtask-123", "application/json", false},
		{"image-iframe-v1", "POST", "/api/sr/tasks", "application/json", false},
		{"image-iframe-v1", "POST", "/api/sr/upload", "", true},
		{"image-iframe-v1", "POST", "/api/artifacts/upload", "", true},
		{"video-iframe-v1", "POST", "/api/artifacts/import", "", true},
		{"image-iframe-v1", "GET", "/artifacts/art-1/thumbnail?edge=320", "binary", false},
		{"image-iframe-v1", "GET", "/artifacts/art-1/thumbnail?bad=1", "", true},
		{"video-iframe-v1", "POST", "/api/sr/upload", "", true},
	}
	for _, tc := range cases {
		got, err := legacyRoute(tc.adapter, tc.method, tc.target)
		if tc.wantErr {
			if err == nil {
				t.Errorf("%s %s %s: expected error, got %+v", tc.adapter, tc.method, tc.target, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s %s %s: unexpected error: %v", tc.adapter, tc.method, tc.target, err)
			continue
		}
		if got.kind != tc.wantKind {
			t.Errorf("%s %s %s: kind=%q, want %q", tc.adapter, tc.method, tc.target, got.kind, tc.wantKind)
		}
	}
}
