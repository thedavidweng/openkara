package separator

import "testing"

// Every Windows has at least the software adapter, also without a GPU.
func TestDXGIAdaptersReadsNames(t *testing.T) {
	adapters, err := dxgiAdapters()
	if err != nil || len(adapters) == 0 {
		t.Fatalf("adapters = %v, %v", adapters, err)
	}
	for _, adapter := range adapters {
		t.Logf("%+v", adapter)
		if adapter.name == "" || adapter.name[0] == ' ' {
			t.Fatalf("adapter has no name: %+v", adapter)
		}
	}
}
