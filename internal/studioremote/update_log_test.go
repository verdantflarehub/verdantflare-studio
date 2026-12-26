package studioremote

import "testing"

func TestUpdateLogPath(t *testing.T) {
	const path = "/studio/appcenter/v2/logs/apimart"
	if !Allowed("GET", path) || Allowed("POST", path) || Allowed("GET", path+"/extra") || Allowed("GET", path+"?appId=b") {
		t.Fatal("unexpected update log route policy")
	}
}
