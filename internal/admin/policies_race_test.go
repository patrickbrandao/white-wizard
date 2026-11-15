package admin

import (
	"fmt"
	"sync"
	"testing"

	"github.com/patrickbrandao/white-wizard/internal/config"
	"github.com/patrickbrandao/white-wizard/internal/limits"
)

// Patches and policy applications run concurrently: every patch answered
// with success must survive in the final configuration (no lost update),
// and the last policy version stays in effect.
func TestPoliciesNeverLosePatch(t *testing.T) {
	pol := &limits.PolicyApplier{Log: quiet}
	s := newServer(t, fastCfg, func(o *Options) { o.Override = func(c *config.Config) { pol.Override(c) } })
	s.OnReload(pol.Committed)
	pol.Current, pol.Apply, pol.Update = s.Config, s.Apply, s.Update

	const n = 40
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 1; i <= n; i++ {
			body := fmt.Sprintf(`{"keys":{"k%d":{"key":"sk-k%d"}}}`, i, i)
			if _, err := s.Patch([]byte(body)); err != nil {
				t.Errorf("patch %d: %v", i, err)
			}
		}
	}()
	go func() {
		defer wg.Done()
		for v := int64(1); v <= n; v++ {
			pol.Offer(limits.Policies{Version: v, Tiers: map[string]config.Limits{"t": {RPM: int(v)}}}, nil)
		}
	}()
	wg.Wait()

	c := s.Config()
	labels := map[string]bool{}
	for _, k := range c.Keys {
		labels[k.Label] = true
	}
	for i := 1; i <= n; i++ {
		if !labels[fmt.Sprintf("k%d", i)] {
			t.Errorf("patch k%d lost", i)
		}
	}
	if pol.Version() != n || c.Tiers["t"].Limits.RPM != n {
		t.Errorf("policies: version %d, rpm %d, want %d", pol.Version(), c.Tiers["t"].Limits.RPM, n)
	}
}
