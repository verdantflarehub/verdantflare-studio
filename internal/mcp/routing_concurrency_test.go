package mcp

import (
	"sync"
	"testing"
)

func TestParallelRoutingOfMediaReads(t *testing.T) {
	g := &Gateway{services: map[string]ServiceRegistration{
		"world":  {Domain: "world", AppID: "world"},
		"legacy": {Domain: "legacy", Endpoint: "https://legacy.invalid"},
	}}
	g.UpdateInstalledFacts([]InstalledAppFact{{AppID: "world", State: "installed", MCPService: "world"}})
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				g.ListTools()
				g.OperatorCapabilities("image")
			}
		}()
	}
	wg.Wait()
	if !g.knownExplicitApps["world"] {
		t.Fatal("explicit app binding lost")
	}
}
